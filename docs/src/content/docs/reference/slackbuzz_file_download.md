---
title: "slackbuzz file download"
description: "Auto-generated reference for slackbuzz file download"
---

## slackbuzz file download

Download files shared in Slack

### Synopsis

Download files shared in Slack to disk.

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

Downloads use your user token; --as-bot uses the bot token instead.

```
slackbuzz file download <file-id|file-link|message-link>... [flags]
```

### Examples

```
  # A file by ID, into the current directory
  slackbuzz file download F0CL61CBC11

  # Every file on a message, into ~/Downloads
  slackbuzz file download https://myteam.slack.com/archives/D01MB5GCKDW/p1795473494076229 -o ~/Downloads

  # Find a DM's files, then fetch one
  slackbuzz message list @alice --json --jq '.[].files[]? | {id, name}'
  slackbuzz file download F0CL61CBC11 --json
```

### Options

```
      --as-bot            Download with the bot token instead of the user token
      --force             Overwrite an existing file instead of adding the file ID to the name
  -h, --help              help for download
      --jq string         Filter JSON output using a jq expression
      --json              Output JSON
  -o, --output string     Directory to save files in (default ".")
      --template string   Format JSON output using a Go template
```

### SEE ALSO

* [slackbuzz file](/slackbuzz-cli/reference/slackbuzz_file/)	 - Search, download, upload, and manage files

