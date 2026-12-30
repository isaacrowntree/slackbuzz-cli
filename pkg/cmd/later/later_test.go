package later

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/isaacrowntree/slackbuzz-cli/internal/api"
	"github.com/isaacrowntree/slackbuzz-cli/internal/slackapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type todo = map[string]any

func message(id, status, ts string) todo {
	return todo{"id": id, "status": status, "source_type": "message", "channel_id": "C1", "message_ts": ts}
}

// fakeTodos behaves like Slack's todos.* methods over an in-memory list.
type fakeTodos struct {
	todos    []todo
	requests []string // "method key=value…" for each call
	failWith string
}

func (f *fakeTodos) client(t *testing.T) *slackapi.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		method := r.URL.Path[1:]
		f.requests = append(f.requests, method+" "+r.Form.Encode())
		reply := f.handle(method, r.Form)
		if f.failWith != "" {
			reply = map[string]any{"ok": false, "error": f.failWith}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(srv.Close)
	c := slackapi.NewWithHTTP("xoxp-test", srv.Client())
	c.BaseURL = srv.URL
	return c
}

func (f *fakeTodos) handle(method string, form url.Values) map[string]any {
	switch method {
	case "todos.create":
		for _, t := range f.todos {
			if t["channel_id"] == form.Get("channel_id") && t["message_ts"] == form.Get("message_ts") {
				return map[string]any{"ok": false, "error": "already_saved"}
			}
		}
		t := message("new", "pending", form.Get("message_ts"))
		f.todos = append(f.todos, t)
		return map[string]any{"ok": true, "todo": t}
	case "todos.list":
		var match []todo
		for _, t := range f.todos {
			if t["status"] == form.Get("status") {
				match = append(match, t)
			}
		}
		start, _ := strconv.Atoi(form.Get("cursor"))
		limit, _ := strconv.Atoi(form.Get("limit"))
		if limit < 1 || limit > 50 {
			return map[string]any{"ok": false, "error": "invalid_arguments"}
		}
		end, next := min(start+limit, len(match)), ""
		if end < len(match) {
			next = strconv.Itoa(end)
		}
		return map[string]any{"ok": true, "todos": match[start:end], "response_metadata": map[string]any{"next_cursor": next}}
	case "todos.update":
		for _, t := range f.todos {
			if t["id"] == form.Get("todo_id") {
				t["status"] = form.Get("status")
				return map[string]any{"ok": true, "todo": t}
			}
		}
	}
	return map[string]any{"ok": false, "error": "todo_not_found"}
}

func TestAddTodo(t *testing.T) {
	for _, tc := range []struct {
		name, before, want, after string
	}{
		{"new", "", "Saved", "pending"},
		{"already saved", "pending", "Already saved", "pending"},
		{"snoozed stays snoozed", "snoozed", "Already saved", "snoozed"},
		{"done is reopened", "completed", "Reopened", "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeTodos{}
			if tc.before != "" {
				f.todos = []todo{message("T1", tc.before, "1.000001")}
			}
			got, err := addTodo(context.Background(), f.client(t), "C1", "1.000001")
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			require.Len(t, f.todos, 1)
			assert.Equal(t, tc.after, f.todos[0]["status"])
			assert.Contains(t, f.requests[0], "channel_id=C1&message_ts=1.000001")
		})
	}
}

func TestCompleteTodo(t *testing.T) {
	for _, status := range []string{"pending", "snoozed"} {
		// The match sits past the first page.
		f := &fakeTodos{}
		for i := range 60 {
			f.todos = append(f.todos, message(fmt.Sprint("other", i), status, fmt.Sprintf("9.%06d", i)))
		}
		f.todos = append(f.todos, message("mine", status, "1.000001"))
		_, err := completeTodo(context.Background(), f.client(t), "C1", "1.000001")
		require.NoError(t, err)
		assert.Equal(t, "completed", f.todos[60]["status"])
		assert.Equal(t, status, f.todos[0]["status"], "only the matching to-do changes")
	}

	_, err := completeTodo(context.Background(), (&fakeTodos{}).client(t), "C1", "1.000001")
	assert.ErrorContains(t, err, "isn't in your saved items")
}

func TestListTodos_PagesUpToLimit(t *testing.T) {
	f := &fakeTodos{todos: []todo{{"id": "done", "status": "completed"}}}
	for i := range 120 {
		f.todos = append(f.todos, todo{"id": strconv.Itoa(i), "status": "pending"})
	}
	c := f.client(t)
	for limit, want := range map[int]int{5: 5, 50: 50, 70: 70, 500: 120} {
		got, err := listTodos(context.Background(), c, "pending", limit)
		require.NoError(t, err)
		assert.Len(t, got, want)
	}
	_, err := listTodos(context.Background(), c, "pending", 0)
	assert.Error(t, err)
}

func TestResolveMessageChannel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, map[string]string{
			"/conversations.list": `{"ok":true,"channels":[{"id":"C1","name":"general"}]}`,
			"/users.list":         `{"ok":true,"members":[{"id":"U1","name":"general"}]}`,
			"/conversations.open": `{"ok":true,"channel":{"id":"D1"}}`,
		}[r.URL.Path])
	}))
	defer srv.Close()
	c := slackapi.NewWithHTTP("xoxp-test", srv.Client())
	c.BaseURL = srv.URL
	for target, want := range map[string]string{"general": "C1", "#general": "C1", "@general": "D1", "U018Y0Y9HSN": "D1", "D9": "D9"} {
		got, err := resolveMessageChannel(api.NewResolver(c), target)
		require.NoError(t, err, target)
		assert.Equal(t, want, got, target)
	}
}

func TestTodoError(t *testing.T) {
	_, err := addTodo(context.Background(), (&fakeTodos{failWith: "missing_scope"}).client(t), "C1", "1.0")
	err = todoError(err)
	assert.ErrorIs(t, err, slackapi.ErrMissingScope)
	assert.ErrorContains(t, err, "slackbuzz app update")

	_, err = addTodo(context.Background(), (&fakeTodos{failWith: "feature_not_enabled"}).client(t), "C1", "1.0")
	assert.ErrorContains(t, todoError(err), "aren't available")
}
