package file

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"github.com/triptechtravel/slackbuzz-cli/internal/api"
	"github.com/triptechtravel/slackbuzz-cli/internal/slackapi"
	"github.com/triptechtravel/slackbuzz-cli/pkg/cmdutil"
)

type downloadOptions struct {
	outDir string
	force  bool
	asBot  bool
	json   cmdutil.JSONFlags
}

type downloadResult struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// NewCmdDownload returns the "file download" command.
func NewCmdDownload(f *cmdutil.Factory) *cobra.Command {
	opts := &downloadOptions{}
	cmd := &cobra.Command{
		Use:   "download <file-id|file-link|message-link>...",
		Short: "Download files shared in Slack",
		Long: `Download files shared in Slack to disk.

Each argument is one of:
  - a file ID (F…), as shown in message list --json under "files"
  - a file link (https://<team>.slack.com/files/U…/F…/name, or a files.slack.com URL)
  - a message link (https://<team>.slack.com/archives/C…/p…): every file on that message

Files are saved under --output (default: the current directory) with their
Slack names. Existing files are left alone unless --force is given.

Downloads use your user token; --as-bot uses the bot token instead.`,
		Example: `  # A file by ID, into the current directory
  slackbuzz file download F0CL61CBC11

  # Every file on a message, into ~/Downloads
  slackbuzz file download https://myteam.slack.com/archives/D01MB5GCKDW/p1795473494076229 -o ~/Downloads

  # Find a DM's files, then fetch one
  slackbuzz message list @alice --json --jq '.[].files[]? | {id, name}'
  slackbuzz file download F0CL61CBC11 --json`,
		Args:              cobra.MinimumNArgs(1),
		PersistentPreRunE: cmdutil.NeedsAuth(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDownload(f, opts, args)
		},
	}
	cmd.Flags().StringVarP(&opts.outDir, "output", "o", ".", "Directory to save files in")
	cmd.Flags().BoolVar(&opts.force, "force", false, "Overwrite files that already exist")
	cmd.Flags().BoolVar(&opts.asBot, "as-bot", false, "Download with the bot token instead of the user token")
	cmdutil.AddJSONFlags(cmd, &opts.json)
	return cmd
}

var (
	fileIDPattern     = regexp.MustCompile(`^F[A-Z0-9]{6,}$`)
	fileIDInURL       = regexp.MustCompile(`(?:^|[/-])(F[A-Z0-9]{6,})(?:[/-]|$)`)
	messageURLPattern = regexp.MustCompile(`/archives/([A-Z0-9]+)/p(\d{10})(\d{6})`)
)

// downloadTarget is a parsed argument: either a file ID, or a message
// whose files should all be fetched.
type downloadTarget struct {
	fileID   string
	channel  string
	ts       string
	threadTS string
}

func parseDownloadTarget(arg string) (downloadTarget, error) {
	arg = strings.TrimSpace(arg)
	if fileIDPattern.MatchString(arg) {
		return downloadTarget{fileID: arg}, nil
	}
	u, err := url.Parse(arg)
	if err != nil || u.Host == "" {
		return downloadTarget{}, fmt.Errorf("%q is not a file ID (F…), file link or message link", arg)
	}
	if m := messageURLPattern.FindStringSubmatch(u.Path); m != nil {
		return downloadTarget{channel: m[1], ts: m[2] + "." + m[3], threadTS: u.Query().Get("thread_ts")}, nil
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if m := fileIDInURL.FindStringSubmatch(seg); m != nil {
			return downloadTarget{fileID: m[1]}, nil
		}
	}
	return downloadTarget{}, fmt.Errorf("no file ID or message in link %q", arg)
}

// safeName keeps a Slack file name inside the output directory.
func safeName(name, id string) string {
	name = strings.NewReplacer("/", "_", "\\", "_", "\x00", "").Replace(name)
	name = strings.TrimLeft(strings.TrimSpace(name), ".")
	if name == "" {
		return id
	}
	return name
}

func runDownload(f *cmdutil.Factory, opts *downloadOptions, args []string) error {
	ios := f.IOStreams
	var client *api.Client
	var err error
	if opts.asBot {
		client, err = f.BotClient()
	} else {
		client, err = f.UserClient()
	}
	if err != nil {
		return err
	}
	ctx := context.Background()

	var files []*slackapi.File
	for _, arg := range args {
		t, err := parseDownloadTarget(arg)
		if err != nil {
			return err
		}
		if t.fileID != "" {
			resp, err := slackapi.FilesInfo(ctx, client.API, &slackapi.FilesInfoParams{File: t.fileID})
			if err != nil {
				return fmt.Errorf("files.info %s: %s", t.fileID, api.FormatError(err))
			}
			if resp.File == nil {
				return fmt.Errorf("files.info %s: no file in response", t.fileID)
			}
			files = append(files, resp.File)
			continue
		}
		msgFiles, err := messageFiles(ctx, client, t)
		if err != nil {
			return err
		}
		if len(msgFiles) == 0 {
			return fmt.Errorf("message %s in %s has no files", t.ts, t.channel)
		}
		files = append(files, msgFiles...)
	}

	if err := os.MkdirAll(opts.outDir, 0o755); err != nil {
		return err
	}
	var results []downloadResult
	taken := map[string]bool{}
	for _, file := range files {
		res, err := saveFile(ctx, client, file, opts, taken)
		if err != nil {
			if errors.Is(err, slackapi.ErrDownloadAuth) {
				return fmt.Errorf("%s: %w\nRun 'slackbuzz auth status' to check the token, or try --as-bot", file.ID, err)
			}
			return fmt.Errorf("%s: %w", file.ID, err)
		}
		results = append(results, res)
		if !opts.json.WantsJSON() {
			fmt.Fprintf(ios.Out, "%s Saved %s\n", ios.ColorScheme().Green("✓"), res.Path)
		}
	}
	if opts.json.WantsJSON() {
		return opts.json.OutputJSON(ios.Out, results)
	}
	return nil
}

// messageFiles returns the files on the message a permalink points at. A
// thread reply isn't in channel history, so its permalink's thread_ts (when
// present) is used to look it up in the thread instead.
func messageFiles(ctx context.Context, client *api.Client, t downloadTarget) ([]*slackapi.File, error) {
	var msgs []*slackapi.Message
	if t.threadTS != "" && t.threadTS != t.ts {
		resp, err := slackapi.ConversationsReplies(ctx, client.API, &slackapi.ConversationsRepliesParams{
			Channel: t.channel, TS: t.threadTS, Oldest: t.ts, Latest: t.ts, Inclusive: true, Limit: 2,
		})
		if err != nil {
			return nil, fmt.Errorf("conversations.replies: %s", api.FormatError(err))
		}
		msgs = resp.Messages
	} else {
		resp, err := slackapi.ConversationsHistory(ctx, client.API, &slackapi.ConversationsHistoryParams{
			Channel: t.channel, Oldest: t.ts, Latest: t.ts, Inclusive: true, Limit: 1,
		})
		if err != nil {
			return nil, fmt.Errorf("conversations.history: %s", api.FormatError(err))
		}
		msgs = resp.Messages
	}
	for _, m := range msgs {
		if m.TS == t.ts {
			return m.Files, nil
		}
	}
	return nil, fmt.Errorf("message %s not found in %s (a thread reply's link needs its ?thread_ts=)", t.ts, t.channel)
}

// saveFile downloads to a temp file beside the destination and renames it
// into place only once the whole body arrived, so a failed or rejected
// download never leaves a partial file or Slack's sign-in page on disk.
func saveFile(ctx context.Context, client *api.Client, file *slackapi.File, opts *downloadOptions, taken map[string]bool) (downloadResult, error) {
	src := file.URLPrivateDownload
	if src == "" {
		src = file.URLPrivate
	}
	name := safeName(file.Name, file.ID)
	if taken[name] {
		ext := filepath.Ext(name)
		name = strings.TrimSuffix(name, ext) + "-" + file.ID + ext
	}
	taken[name] = true
	dest := filepath.Join(opts.outDir, name)
	if _, err := os.Stat(dest); err == nil && !opts.force {
		return downloadResult{}, fmt.Errorf("%s already exists (use --force to overwrite)", dest)
	}

	tmp, err := os.CreateTemp(opts.outDir, ".slackbuzz-download-*")
	if err != nil {
		return downloadResult{}, err
	}
	defer os.Remove(tmp.Name())
	n, err := slackapi.DownloadFile(ctx, client.API, src, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return downloadResult{}, err
	}
	// CreateTemp makes the file 0600; give it a normal download's mode.
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return downloadResult{}, err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return downloadResult{}, err
	}
	return downloadResult{ID: file.ID, Name: file.Name, Path: dest, Size: n}, nil
}
