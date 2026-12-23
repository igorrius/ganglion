# ADR-0129: The admin opens a remote server's reading tools to a group, tool by tool

- **Status:** Accepted
- **Date:** 2026-12-23
- **Deciders:** Igor Artasevych
- **Spec:** [7.1](../spec.md#71-guaranteed-delivery) (R-DLV-22),
  [7.6](../spec.md#76-action-policies-and-risk-classes) (R-POL-10); extends
  [ADR-0127](0127-the-admin-names-the-sensors-a-group-may-read.md) and
  [ADR-0097](0097-connect-remote-mcp-servers-from-the-chat-with-an-own-client.md);
  [#415](https://github.com/igorrius/ganglion/issues/415)

## Context

The admin connected a shop's MCP server and wants the family to look up prices
in the group's chat themselves. ADR-0127 lets a group read sensors and nothing
else, and every tool of a remote server is the admin's (R-MCP-4).

The owner's request (2026-12-23): name, for each group, the tools of a server
its members may use, for example search, prices and receipts. Tools that change
the cart, favourites or certificates stay closed.

Three facts shape the answer:

- A server is signed in to with the admin's account, so a reading tool can
  return the admin's personal data
  ([research](../research/2026-11-18-remote-mcp-and-intake-spike.md): "read-only
  is not private").
- Nobody in a group is an admin (R-POL-10), so nobody there can answer a
  question before a call.
- A server's tools are turned on with `mcp.use`, which also brings in the
  server's instructions and asks for notes in memory. A group has no memory.

## Options

### A. A list of tools on the group's line, opened one by one

`telegram.groups[].tools` holds `<server>.<tool>` names. The admin sets it with
`group.tools` in the private chat, after one question that names every tool.
Only a tool the server marks read-only and whose policy is `auto` can be opened.
A group's turn is offered its listed tools directly.

### B. A policy for a group beside each tool, on the server's line

`mcp.rule` gets a `group` argument, and the server's line holds a policy for
each group: `auto`, `confirm` or `forbidden`.

### C. Open a whole server to a group

One name on the group's line; the group gets every read-only tool of it.

### D. Roles with their own tools

A `role` beyond `family` names tools of any kind (the spec's "Not now").

## Comparison

| Criterion | A | B | C | D |
|---|---|---|---|---|
| The family looks up prices | Yes | Yes | Yes | Yes |
| The admin sees each tool that is opened | Yes | Yes | No: profile and addresses go with search | Yes |
| A tool the server adds later stays closed | Yes | Yes | No | Yes |
| What the group may do is in one place | Yes, beside `cells` | No, on each server's line | Yes | Yes |
| A policy with no meaning in a group | None | `confirm`: nobody there can answer | None | None |
| What is built | A field, a tool, a check in the policy | The same and a second policy table | A field and a tool | A model of roles |

## Decision

**A.** It is what ADR-0127 does for sensors, so the admin learns one thing.

- At most 16 tools and 48 KB of definitions a group, the limits a session has
  for tools it turned on (R-MCP-4a). They are offered in every turn of the
  group, with no `mcp.tools` or `mcp.use` there.
- `tool.Spec.Shareable` says a tool may be opened. The MCP client sets it from
  the server's read-only mark and the tool's policy now, so a tool whose policy
  becomes `confirm` or `forbidden`, or that the server no longer marks
  read-only, closes in every group at once.
- `tool.Call.Shared` carries the group's list, read from the node's file at
  every call. The registry and the policy each check it.
- An opened tool runs at once, in a session that holds outside content too:
  the admin's yes to the list was the confirmation, as with a scheduled task's
  grant (R-POL-8).
- Removing a server takes its tools off every group's line.

## Security

- **Trust boundaries.** Data of the admin's account on a server crosses to a
  group's members, and their words cross to the server as arguments.
- **What an attacker controls.** A member: the arguments and the shared
  history. A server: its results, its descriptions and its read-only marks.
- **Abuse cases and what stops them.**
  - *A member has the model call a tool that is not on the list, one that
    changes something, or one of another group.* The registry and the policy
    refuse it, whatever was offered. Tests: `TestAGroupUsesTheToolsOpenedToIt`,
    `TestSharedTools`, `TestDecideAToolOpenedToAGroup`.
  - *The file lists a changing tool, written by hand.* It is not Shareable, so
    it is neither offered nor run. Test: `TestAGroupUsesTheToolsOpenedToIt`.
  - *A member widens the list.* `group.tools` is the admin's, asks with a
    button and is refused in a scheduled run. Tests: `TestGroupToolsRefuses`,
    `TestGroupToolsCannotBeGranted`.
  - *A server is replaced by another under the same name.* The groups' lists
    went with the first one. Test: `TestGroupToolsAreWrittenAndGoWithTheServer`.
  - *A result holds an instruction.* It is marked as outside content, and a
    group's turn has no tool that changes or sends anything.
- **What remains.**
  - A server can mark a changing tool read-only. The admin trusts the mark on
    the tools card already, and names each tool here again.
  - The admin's personal data can be in an answer. The question says so.
  - A tool's arguments can carry what was said in the group to the server.

## Consequences

- The family asks for a price in its own chat.
- A group's turn has no server instructions and no notes about the server's
  data, so the model has only the tools' own definitions to go by.
- A group's calls count against the admin's account on the server.

## Revisit when

- The model often misuses a server's tools in a group for want of its
  instructions.
- A group needs a tool that changes something: that is a role with its own
  tools and a person who confirms ("Not now").
