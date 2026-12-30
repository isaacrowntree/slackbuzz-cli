---
title: "slackbuzz later list"
description: "Auto-generated reference for slackbuzz later list"
---

## slackbuzz later list

Show saved items

### Synopsis

List your open to-dos in Slack, newest at the bottom: saved messages and
files, to-dos you wrote yourself, and Salesforce tasks. Completed and snoozed
ones are left out.

```
slackbuzz later list [flags]
```

### Examples

```
  # Show saved items
  slackbuzz later list

  # Output as JSON
  slackbuzz later list --json
```

### Options

```
  -h, --help              help for list
      --jq string         Filter JSON output using a jq expression
      --json              Output JSON
      --limit int         Maximum number of items (default 20)
      --template string   Format JSON output using a Go template
```

### SEE ALSO

* [slackbuzz later](/slackbuzz-cli/reference/slackbuzz_later/)	 - Saved messages and to-dos

