package later

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/isaacrowntree/slackbuzz-cli/internal/api"
	"github.com/isaacrowntree/slackbuzz-cli/internal/slackapi"
	"github.com/isaacrowntree/slackbuzz-cli/internal/text"
	"github.com/isaacrowntree/slackbuzz-cli/pkg/cmdutil"
	"github.com/spf13/cobra"
)

// NewCmdLater returns the "later" command group.
func NewCmdLater(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "later <command>",
		Short: "Saved messages and to-dos",
		Long: `Manage the messages you've saved for later: your to-dos in Slack.

Items saved here show up in Slack, and items saved in Slack show up here.
Requires a user token (xoxp-) with the todos:read and todos:write scopes. If
your app was set up before slackbuzz used them, run "slackbuzz app update".`,
	}

	cmd.AddCommand(newCmdList(f))
	cmd.AddCommand(newCmdAdd(f))
	cmd.AddCommand(newCmdRemove(f))

	return cmd
}

// --- list ---

type listOptions struct {
	factory *cmdutil.Factory
	limit   int
	json    cmdutil.JSONFlags
}

func newCmdList(f *cmdutil.Factory) *cobra.Command {
	opts := &listOptions{factory: f}

	cmd := &cobra.Command{
		Use:   "list",
		Short: "Show saved items",
		Long: `List your open to-dos in Slack, newest at the bottom: saved messages and
files, to-dos you wrote yourself, and Salesforce tasks. Completed and snoozed
ones are left out.`,
		Example: `  # Show saved items
  slackbuzz later list

  # Output as JSON
  slackbuzz later list --json`,
		PersistentPreRunE: cmdutil.NeedsUserToken(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			return listRun(opts)
		},
	}

	cmd.Flags().IntVar(&opts.limit, "limit", 20, "Maximum number of items")
	cmdutil.AddJSONFlags(cmd, &opts.json)

	return cmd
}

// savedItem is a to-do as --json prints it.
type savedItem struct {
	ID        string `json:"id"`
	Type      string `json:"type"` // message, file, manual or salesforce_task
	Text      string `json:"text,omitempty"`
	Channel   string `json:"channel,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
	Permalink string `json:"permalink,omitempty"`
	Created   int    `json:"created,omitempty"`
	Due       int    `json:"due,omitempty"`
}

func listRun(opts *listOptions) error {
	ios := opts.factory.IOStreams
	cs := ios.ColorScheme()

	client, err := opts.factory.UserClient()
	if err != nil {
		return err
	}
	todos, err := listTodos(context.Background(), client.API, "pending", opts.limit)
	if err != nil {
		return todoError(err)
	}

	if opts.json.WantsJSON() {
		items := make([]savedItem, 0, len(todos))
		for _, t := range todos {
			items = append(items, savedItem{
				ID: t.ID, Type: t.SourceType, Text: t.Title, Channel: t.ChannelID,
				Timestamp: t.MessageTS, Permalink: t.Permalink, Created: t.DateCreated, Due: t.DateDue,
			})
		}
		return opts.json.OutputJSON(ios.Out, items)
	}
	if len(todos) == 0 {
		fmt.Fprintln(ios.Out, "No saved items.")
		return nil
	}

	// Newest at the bottom (natural terminal reading order).
	for i := range todos {
		t := todos[len(todos)-1-i]
		when := "saved " + text.RelativeTime(time.Unix(int64(t.DateCreated), 0))
		if t.DateDue > 0 {
			when += ", due " + time.Unix(int64(t.DateDue), 0).Format("2 Jan 2006")
		}
		fmt.Fprintf(ios.Out, "  %d.  %s  %s\n", i+1, cs.Bold(t.SourceType), cs.Gray(when))
		fmt.Fprintf(ios.Out, "      %s\n", text.FormatSlackText(t.Title))
		if t.ChannelID != "" && t.MessageTS != "" {
			fmt.Fprintf(ios.Out, "      %s\n", cs.Gray(t.ChannelID+" "+t.MessageTS))
		}
		if t.Permalink != "" {
			fmt.Fprintf(ios.Out, "      %s\n", cs.Cyan(t.Permalink))
		}
		fmt.Fprintln(ios.Out)
	}
	fmt.Fprintf(ios.Out, "%s\n", text.Pluralize(len(todos), "saved item"))
	return nil
}

// --- add ---

func newCmdAdd(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "add <channel|@user> <timestamp>",
		Short: "Save a message for later",
		Long: `Save a message to your to-dos in Slack. A message you'd already marked as done
is reopened.`,
		Example: `  slackbuzz later add '#general' 1706000000.000000
  slackbuzz later add @alice 1706000000.000000`,
		Args:              cobra.ExactArgs(2),
		PersistentPreRunE: cmdutil.NeedsUserToken(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeRun(f, args[0], args[1], addTodo)
		},
	}
}

// addTodo saves a message and says what happened.
func addTodo(ctx context.Context, c *slackapi.Client, channelID, ts string) (string, error) {
	_, err := slackapi.TodosCreate(ctx, c, &slackapi.TodosCreateParams{ChannelID: channelID, MessageTS: ts})
	if err == nil {
		return "Saved", nil
	}
	var apiErr *slackapi.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "already_saved" {
		return "", err
	}
	// It may be saved but done, which would leave it out of the user's list.
	done, err := findTodo(ctx, c, "completed", channelID, ts)
	if err != nil {
		return "", err
	}
	if done == nil {
		return "Already saved", nil
	}
	if _, err := slackapi.TodosUpdate(ctx, c, &slackapi.TodosUpdateParams{TodoID: done.ID, Status: "pending"}); err != nil {
		return "", err
	}
	return "Reopened", nil
}

// --- remove ---

func newCmdRemove(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <channel|@user> <timestamp>",
		Short: "Mark a saved message as done",
		Long: `Mark a saved message as done, which takes it off your list. Slack has no way
for apps to delete a to-do, so it stays under your completed ones.`,
		Example:           `  slackbuzz later remove '#general' 1706000000.000000`,
		Args:              cobra.ExactArgs(2),
		PersistentPreRunE: cmdutil.NeedsUserToken(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeRun(f, args[0], args[1], completeTodo)
		},
	}
}

// completeTodo marks a saved message as done.
func completeTodo(ctx context.Context, c *slackapi.Client, channelID, ts string) (string, error) {
	for _, status := range []string{"pending", "snoozed"} {
		t, err := findTodo(ctx, c, status, channelID, ts)
		if err != nil {
			return "", err
		}
		if t == nil {
			continue
		}
		if _, err := slackapi.TodosUpdate(ctx, c, &slackapi.TodosUpdateParams{TodoID: t.ID, Status: "completed"}); err != nil {
			return "", err
		}
		return "Marked as done:", nil
	}
	return "", fmt.Errorf("message %s isn't in your saved items (see `slackbuzz later list`)", ts)
}

// --- shared ---

// changeRun resolves the target as the user, applies a change to the to-do for
// that message, and reports it.
func changeRun(f *cmdutil.Factory, target, ts string, change func(context.Context, *slackapi.Client, string, string) (string, error)) error {
	ios := f.IOStreams
	client, err := f.UserClient()
	if err != nil {
		return err
	}
	channelID, err := resolveMessageChannel(api.NewResolver(client.API), target)
	if err != nil {
		return fmt.Errorf("%s", api.FormatResolveError(err, target))
	}
	done, err := change(context.Background(), client.API, channelID, ts)
	if err != nil {
		return todoError(err)
	}
	fmt.Fprintf(ios.Out, "%s %s message %s in %s\n", ios.ColorScheme().Green("✓"), done, ts, target)
	return nil
}

// userIDPattern can't match a channel name: those are always lowercase.
var userIDPattern = regexp.MustCompile(`^[UW][A-Z0-9]{7,}$`)

// resolveMessageChannel finds the conversation a message is in. Only @user or
// a user ID means a DM: a bare name is a channel, never a person who happens
// to match.
func resolveMessageChannel(r *api.Resolver, target string) (string, error) {
	if strings.HasPrefix(target, "@") || userIDPattern.MatchString(target) {
		return r.ResolveDM(target)
	}
	return r.ResolveChannel(target)
}

// maxTodoPage is Slack's limit on todos.list's page size.
const maxTodoPage = 50

// eachTodo walks the user's to-dos with a status, newest first, until visit
// returns false.
func eachTodo(ctx context.Context, c *slackapi.Client, status string, pageSize int, visit func(*slackapi.Todo) bool) error {
	params := &slackapi.TodosListParams{
		Status: status, SortBy: "date_created", SortDirection: "desc", Limit: min(pageSize, maxTodoPage),
	}
	for {
		resp, err := slackapi.TodosList(ctx, c, params)
		if err != nil {
			return err
		}
		for _, t := range resp.Todos {
			if !visit(t) {
				return nil
			}
		}
		next := resp.ResponseMetadata.NextCursor
		if next == "" || next == params.Cursor {
			return nil
		}
		params.Cursor = next
	}
}

func listTodos(ctx context.Context, c *slackapi.Client, status string, limit int) ([]*slackapi.Todo, error) {
	if limit < 1 {
		return nil, fmt.Errorf("--limit must be at least 1")
	}
	var todos []*slackapi.Todo
	err := eachTodo(ctx, c, status, limit, func(t *slackapi.Todo) bool {
		todos = append(todos, t)
		return len(todos) < limit
	})
	return todos, err
}

// findTodo returns the to-do for a message, or nil if there isn't one.
func findTodo(ctx context.Context, c *slackapi.Client, status, channelID, ts string) (*slackapi.Todo, error) {
	var found *slackapi.Todo
	err := eachTodo(ctx, c, status, maxTodoPage, func(t *slackapi.Todo) bool {
		if t.ChannelID == channelID && t.MessageTS == ts {
			found = t
		}
		return found == nil
	})
	return found, err
}

// todoError explains the failures particular to the to-dos API.
func todoError(err error) error {
	var apiErr *slackapi.APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch apiErr.Code {
	case slackapi.CodeMissingScope:
		return fmt.Errorf("%w\nSaved items need the todos:read and todos:write scopes. Run 'slackbuzz app update' to add them and sign in again", err)
	case "feature_not_enabled":
		return fmt.Errorf("to-dos aren't available in this Slack workspace: %w", err)
	}
	return fmt.Errorf("%s: %s", apiErr.Method, api.FormatError(err))
}
