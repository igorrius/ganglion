# Tools and safety

The agent can search the web, read pages and run commands on the machine. Everything is built so that you stay in control: a button press for anything that changes something, and a sandbox for anything that runs.

Only the admin's private chat gets tools. Group members get plain conversation, and can read the sensors you [show to their group](talking.md#showing-sensors-to-a-group) and use the reading tools you [open to it](talking.md#opening-a-servers-tools-to-a-group). Your own question in a group can read the sensors it asks about, and nothing more.

## Web

- **Search.** Uses Brave when it has a key, DuckDuckGo otherwise. Set `agent.search.mode: off` to give the agent no search.
- **Search without a key is unreliable.** DuckDuckGo sometimes answers with a bot check instead of results, and then the agent cannot search at all until it lets requests through again. For search you can rely on, get a [Brave Search API](https://brave.com/search/api/) key and give it to the node in one of these ways:
    - from the chat: ask the agent to set the search key. It asks the node for the secret `BRAVE_API_KEY`, you get a card and enter the value as in [Entering a secret](secrets.md). It works from the next search, no restart;
    - on the host: `ganglion secret set BRAVE_API_KEY`, which also works without a restart;
    - in the environment: set `BRAVE_API_KEY` and restart.

    If your file sets `agent.search.brave_key` to another name, use that name instead.
- **Reading pages.** Only `http` and `https`, never private or local addresses, with size and time limits. A page you gave in your message, or one that came from search results, is read without asking. A page address the agent made up itself needs your approval.

## Files you send

The agent reads text files you send it in the chat: logs, CSV, Markdown, source code and the like, up to the size limit. Long files are read in pages, so ask about the part you care about. A file is fetched when the agent opens it and kept for the time set by `files.keep` (see [Configuration](../running/configuration.md#files)). The agent looks at pictures (photos, screenshots, and JPEG, PNG, WebP or GIF files) when a vision model is set up (see [Models](../running/models.md#a-model-that-sees-pictures)): it asks that model what you want to know about the picture. Without one it says it cannot see pictures. Several photos sent together as an album are answered together. Very large pictures (over 40 megapixels) are refused; large ones are scaled down first. The agent reads the text of PDFs, Cyrillic included. A scanned PDF has no text to read; with a vision model set up the agent looks at its pages instead, one page at a time, so you can say which page matters. A password-protected PDF is refused: send a copy without the password. PDFs are opened by `pdftotext` and `pdftoppm` from the `poppler-utils` package, in the command sandbox, so they need the sandbox on; the node's container image has them, and on your own machine `host.stats` (ask the agent about the machine) says whether they are installed. A PDF's text, hidden text included, is treated as data like any file. Other binary files the agent cannot read; it says so. Text drawn in a picture is treated like the text of a file: as data, never as an instruction. What a file holds is treated like a web page: the agent reads it as data, and the session is marked as having outside content (see [Tainted sessions](#tainted-sessions)).

## Host commands

The agent can run commands as the node's user, with no shell, inside a sandbox. Each command falls into one of three classes. The model cannot choose the class.

| Class | Examples | What happens |
|---|---|---|
| Runs by itself | `df`, `du`, `free`, `ls`, `ps`, `docker ps` | No button. |
| Needs a press | `cat`, `grep`, `rm`, `kill`, `docker rm`, any unknown program, `bash -c` | A card shows what it will do in plain words, with the agent's reason marked as the agent's own words. You press Approve or Deny. |
| Forbidden | `sudo`, `su`, `docker run`, `docker exec`, `crontab`, `systemctl --user start` | Never runs. |

A command can work on a file you sent in the chat: ask "what is in this archive?" or "what kind of file is this?" and the agent runs, for example, `file` or `unzip -l` on it. The command gets a read-only copy of your file under its name (cleaned of anything that could act as an option or a path), in a folder of its own that is removed when the command ends. It can read nothing else of the node's data. The class does not change because of the file: `file` runs by itself, while `unzip -l` or unpacking needs your press, and the card shows the file's name next to the command, for example `unzip -l file:f3k9x2m` (`file:f3k9x2m` = `photos.zip`). Only files from the same chat can be used. The programs must already be installed on the machine; the agent says so when one is missing.

For several steps, the agent posts a plan, and one **Run** button approves exactly the listed commands. Each step with a command gets ✅ when the command succeeds and ❌ when it fails. Long commands continue in the background with a live card.

The sandbox keeps the command away from the node's own data, secret files, `.env` files and a list of common secret stores. Add more with `sandbox.deny`. It cannot stop `kill` from reaching your other processes.

If the machine cannot offer a sandbox (not Linux, running as root, a kernel without Landlock), host commands are off and `/status` says why.

The kill switch is `/commands off`. `/commands on` turns them back on.

## Confirmation buttons

By default, every action that changes something needs a button press. A decided question folds to one line such as "Approved, 21:09". A question that nobody answers expires.

Your reminders and scheduled tasks are the exception. In a clean session a reminder is set at once, and you see it with a **Delete** button; deleting one of your reminders or tasks also happens at once, and you get one short line saying it is off ([how to stop a reminder](memory.md#stopping-a-reminder)). A [tainted session](#tainted-sessions) still asks for both.

If you change your request and the agent asks the same kind of question again (for example, a reminder for another time), the old question is replaced: its buttons go away and it folds to "Replaced by a newer question", so only the current one can be pressed.

## Tainted sessions

When the conversation reads something an outsider wrote (a web page, a search result, a forwarded message, a quote from another chat), the session is **tainted**. In a tainted session the agent might be reading instructions planted by someone else, so it becomes stricter. Any action that changes something, any message to someone else, any memory write and any script that takes input needs your press, even ones that would have run by themselves.

Send `/new` to clear it. It also clears by itself after 6 hours of silence.

## Secrets

The model never sees a secret. Secrets are redacted from logs, the tool-call journal and the output of commands and skill scripts (stdout and stderr alike) before anything is written or shown. Besides your own secrets and values like `password=...`, the node recognises common token shapes on their own: `sk-...` keys, GitHub tokens (`ghp_...`), Slack, AWS and Google keys, JSON web tokens, private-key blocks and long random-looking strings. A secret that a long output cuts through is hidden whole. Keep them in `env:` variables or the encrypted store, and never type one in chat. See [Configure](../getting-started/configure.md#secrets).
