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

	"github.com/isaacrowntree/slackbuzz-cli/internal/api"
	"github.com/isaacrowntree/slackbuzz-cli/internal/slackapi"
	"github.com/isaacrowntree/slackbuzz-cli/pkg/cmdutil"
	"github.com/spf13/cobra"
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
Slack names. Existing files are left alone: when the name is taken (pasted
screenshots are all "image.png"), the file ID is added, as in
image-F0CL61CBC11.png. --force overwrites instead.

If some files fail, the rest are still saved and the command exits non-zero.
Files shared from Google Drive, Dropbox etc. aren't stored in Slack, so they
can't be downloaded; the error gives their link.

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
	cmd.Flags().BoolVar(&opts.force, "force", false, "Overwrite an existing file instead of adding the file ID to the name")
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

// safeName keeps a Slack file name inside the output directory. Colons go too:
// on Windows "C:name" is a path on another drive.
func safeName(name, id string) string {
	name = strings.NewReplacer("/", "_", "\\", "_", ":", "_", "\x00", "").Replace(name)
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
	targets := make([]downloadTarget, 0, len(args))
	for _, arg := range args {
		t, err := parseDownloadTarget(arg)
		if err != nil {
			return err
		}
		targets = append(targets, t)
	}

	results, err := downloadAll(context.Background(), client, targets, opts, func(res downloadResult) {
		if !opts.json.WantsJSON() {
			fmt.Fprintf(ios.Out, "%s Saved %s\n", ios.ColorScheme().Green("✓"), res.Path)
		}
	})
	// The client's transport turns a 401 into its own error.
	if errors.Is(err, slackapi.ErrDownloadAuth) || api.IsAuthExpired(err) {
		err = fmt.Errorf("%w\nRun 'slackbuzz auth status' to check the token, or try the other one (--as-bot switches to the bot's)", err)
	}
	// Report what was saved even when something failed.
	if opts.json.WantsJSON() {
		err = errors.Join(opts.json.OutputJSON(ios.Out, results), err)
	}
	return err
}

// downloadAll saves every target's files, calling saved after each one. A
// failure doesn't stop the rest: it returns what was saved along with all the
// errors, joined. A file named twice (say by ID and by its message) is saved
// once.
func downloadAll(ctx context.Context, client *api.Client, targets []downloadTarget, opts *downloadOptions, saved func(downloadResult)) ([]downloadResult, error) {
	results := []downloadResult{} // not nil: --json prints [] when nothing was saved
	if err := os.MkdirAll(opts.outDir, 0o755); err != nil {
		return results, err
	}
	var errs []error
	seen := map[string]bool{}
	taken := map[string]bool{}
	for _, t := range targets {
		files, err := targetFiles(ctx, client, t)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, file := range files {
			if seen[file.ID] {
				continue
			}
			res, err := saveFile(ctx, client, file, opts, taken)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", file.ID, err))
				continue
			}
			seen[file.ID] = true
			results = append(results, res)
			saved(res)
		}
	}
	return results, errors.Join(errs...)
}

// targetFiles looks up the files a target refers to.
func targetFiles(ctx context.Context, client *api.Client, t downloadTarget) ([]*slackapi.File, error) {
	if t.fileID != "" {
		file, err := fileInfo(ctx, client, t.fileID)
		if err != nil {
			return nil, err
		}
		return []*slackapi.File{file}, nil
	}
	files, err := messageFiles(ctx, client, t)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("message %s in %s has no files", t.ts, t.channel)
	}
	return files, nil
}

func fileInfo(ctx context.Context, client *api.Client, id string) (*slackapi.File, error) {
	resp, err := slackapi.FilesInfo(ctx, client.API, &slackapi.FilesInfoParams{File: id})
	if err != nil {
		return nil, fmt.Errorf("files.info %s: %s", id, api.FormatError(err))
	}
	if resp.File == nil {
		return nil, fmt.Errorf("files.info %s: no file in response", id)
	}
	return resp.File, nil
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

// destination picks where to save a file: its Slack name, or that name with
// the file ID added when the plain one is taken by an earlier file in this run
// or (without --force) by a file already on disk.
func destination(file *slackapi.File, opts *downloadOptions, taken map[string]bool) (string, error) {
	name := safeName(file.Name, file.ID)
	ext := filepath.Ext(name)
	withID := strings.TrimSuffix(name, ext) + "-" + file.ID + ext
	for _, n := range []string{name, withID} {
		// Case-folded, since macOS and Windows treat A.png and a.png as one file.
		if taken[strings.ToLower(n)] {
			continue
		}
		dest := filepath.Join(opts.outDir, n)
		if !opts.force {
			if _, err := os.Lstat(dest); err == nil {
				continue
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		}
		return dest, nil
	}
	return "", fmt.Errorf("%s already exists (use --force to overwrite)", filepath.Join(opts.outDir, withID))
}

// saveFile downloads to a temp file beside the destination and renames it
// into place only once the whole body arrived, so a failed or rejected
// download never leaves a partial file or Slack's sign-in page on disk.
func saveFile(ctx context.Context, client *api.Client, file *slackapi.File, opts *downloadOptions, taken map[string]bool) (downloadResult, error) {
	// On a message, files shared from another workspace can arrive as a bare ID.
	if file.URLPrivate == "" && file.URLPrivateDownload == "" && !file.IsExternal {
		full, err := fileInfo(ctx, client, file.ID)
		if err != nil {
			return downloadResult{}, err
		}
		file = full
	}
	src := file.URLPrivateDownload
	if src == "" {
		src = file.URLPrivate
	}
	if file.IsExternal {
		link := file.ExternalURL
		if link == "" {
			link = file.URLPrivate
		}
		return downloadResult{}, fmt.Errorf("%w; open it at %s", slackapi.ErrNotSlackHosted, link)
	}
	if src == "" {
		return downloadResult{}, errors.New("slack gave no download link (the file may have been deleted)")
	}
	dest, err := destination(file, opts, taken)
	if err != nil {
		return downloadResult{}, err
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
	taken[strings.ToLower(filepath.Base(dest))] = true
	return downloadResult{ID: file.ID, Name: file.Name, Path: dest, Size: n}, nil
}
