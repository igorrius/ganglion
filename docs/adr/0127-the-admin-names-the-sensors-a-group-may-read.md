# ADR-0127: The admin names the sensors a group may read, and one read-only tool answers them there

- **Status:** Accepted
- **Date:** 2026-12-23
- **Deciders:** Igor Artasevych
- **Spec:** [7.1](../spec.md#71-guaranteed-delivery) (R-DLV-20),
  [7.6](../spec.md#76-action-policies-and-risk-classes) (R-POL-10),
  [7.8](../spec.md#78-security-and-operations-mvp); extends
  [ADR-0076](0076-telegram-groups-and-the-addressing-rule.md);
  [#411](https://github.com/igorrius/ganglion/issues/411)

## Context

A module posts the home battery's charge into a topic of the family's forum
(ADR-0079). Asked there how charged the battery is, the agent said that no
device of the home was connected. Three facts met:

- The core rules, the same in every chat, said "No device of the home is
  connected yet". That was true before modules reported cells.
- Nobody is an admin in a group (R-POL-10), and every tool is the admin's,
  `cells.list` and `cells.get` included. The model had nothing to look with.
- A module's message to a group leaves no note in the group's history
  (R-RUN-18), so the model did not know of the reading it was asked about.

ADR-0076 left this open: "Revisit when a group needs tools". The owner's
ruling (2026-12-23): the group may see the sensors the owner picks, and only
read them.

## Options

### A. A list of sensors on the group's line, read by a tool of its own

`telegram.groups[].cells` holds cell ids. `cells.shared`, a tool with no
arguments, answers the values of the sensors on the list of the group the
message came from. The admin sets the list with `group.cells`, in words, in
the private chat.

### B. Offer `cells.list` and `cells.get` in every connected group

The existing tools lose `AdminOnly`. A group sees every sensor of the node,
those of modules installed later too.

### C. Put a module's message into the group's history

The model then answers from the last message the module sent.

### D. Correct the core rule and nothing else

The agent says it cannot see devices from this chat.

## Comparison

| Criterion | A | B | C | D |
|---|---|---|---|---|
| The family gets the battery's charge | Yes, the current one | Yes, the current one | An old one, and only what the module wrote | No |
| A new sensor stays private until the admin says so | Yes | No | Only if its module does not write there | Yes |
| The model or a member can widen what is shown | No: the tool takes no arguments | No, all is shown already | No | — |
| A module's text stays away from the model (R-RUN-13) | Yes, a string value is marked as outside content | The same | No | Yes |
| What is built | A field, a tool, an admin's tool | A flag | A note and a rule for its taint | One sentence |

## Decision

**A, with D's correction of the core rule** (owner, 2026-12-23). A sensor
may say when nobody is at home, so what a group sees is the admin's word for
each sensor, not a default.

- The list holds at most 32 ids, each a sensor of the node when it is set. A
  switch is never shown: its state goes with a wish to change it, and that
  is a role's question.
- The node's file is read at every turn and at every call, so a change holds
  from the next message, with no restart.
- `cells.shared` is offered only in a group whose list is not empty. A
  history is not read there, only the current values and their age.
- C is not taken: a fresh reading answers the question better than a message
  from hours ago.
- The core rule now says that the tools of this conversation are what the
  agent knows about devices, and that without one it says it cannot see them
  from this chat.

## Security

- **Trust boundaries.** Values of the node's cells now cross to a group's
  members, who are not on the node's list. It is the first tool that is not
  the admin's.
- **What an attacker controls.** A member: the text of messages and the
  group's shared history. A module: the values of its own cells.
- **Abuse cases and what stops them.**
  - *A member talks the model into reading another sensor or another group's.*
    The tool has no arguments; the group comes from the transport and the
    list from the node's file. Tests:
    `TestCellsSharedReadsOnlyTheGroupsSensors`,
    `TestAGroupReadsTheSensorsShownToIt`.
  - *The model calls the tool where nothing is shown.* `Run` checks the list
    itself and refuses, whatever was offered; a list that cannot be read
    shows nothing. Test: `TestCellsSharedRefusesElsewhere`.
  - *A member widens the list.* `group.cells` is the admin's, nobody is an
    admin in a group, and it asks with a button. A scheduled run can use
    neither tool. Tests: `TestGroupCellsRefuses`,
    `TestGroupCellToolsCannotBeGranted`.
  - *A module's string value is an instruction.* It is marked as outside
    content (R-RUN-13), and a group's turn has no tool that acts or sends.
  - *A cell's `about` reaches the model.* It is not in the answer.

## Consequences

- The family asks the battery's charge in its own chat.
- The admin has to name the sensors once for each group.
- A test that no tool is offered to people who are not admins now allows
  exactly this one.
- The model sees a cell's id and value, not what the value means
  ([#165](https://github.com/igorrius/ganglion/issues/165)).

## Revisit when

- A group needs to switch something, or a sensor's history: that is a role
  with its own tools ("Not now").
- Topics of one forum need different sensors.
