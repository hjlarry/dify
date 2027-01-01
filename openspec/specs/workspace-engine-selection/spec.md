# Workspace engine selection

## Purpose

Let a deployment introduce the Go runtime one workspace at a time while keeping the classic runtime available. A workspace has one version for its members and published applications. A single-runtime installation continues to run independently.

## Requirements

### Requirement: Choose a version for the active workspace

Only the owner or an administrator SHALL change the active workspace's preference. The choice SHALL survive a restart or cache loss. The setting SHALL remain accessible from both versions in a dual deployment.

#### Scenario: A manager switches with pending approvals

- **GIVEN** an active workspace with runs waiting for human input
- **WHEN** the manager considers switching to the new version
- **THEN** they can see how many pending approvals belong to that workspace before confirming
- **AND** the saved choice applies to new requests without changing the account, application identifiers or keys

#### Scenario: A member cannot change the choice

- **WHEN** an ordinary member tries to change the version or a manager specifies a different workspace
- **THEN** no preference is changed for another workspace and unauthorized changes are rejected

### Requirement: Route consistently and allow emergency rollback

An emergency return to classic SHALL take precedence over saved choices, which take precedence over a stable rollout assignment. Unselected workspaces default to classic. Routing SHALL NOT authorize a request, change account state or consume a credential.

#### Scenario: Restore a saved choice after an override

- **GIVEN** a workspace opted into the new version
- **WHEN** an operator forces classic and later clears the override
- **THEN** new requests go to classic during the override and use the saved version again afterwards

#### Scenario: Route by the owner of a request

- **WHEN** a member uses the console or a caller uses an application key, a shared app, a published tool or a trigger
- **THEN** the request follows the associated workspace and the selected runtime performs its normal access checks
- **AND** an unrelated browser session or client-provided routing hint cannot select another workspace's version

#### Scenario: A routing decision is unavailable

- **WHEN** ownership cannot be resolved or the routing service cannot respond in time
- **THEN** a new request goes to classic without submitting it to both runtimes

#### Scenario: Switching does not restart work

- **WHEN** the workspace version changes while a response is streaming
- **THEN** the stream continues on its original runtime and new requests use the selected runtime
- **AND** only one scheduler dispatches recurring work during coexistence

### Requirement: Match the selected runtime's capabilities

The console SHALL refresh its view after a switch and suppress unsupported controls and their automatic requests. Classic workspaces SHALL retain their existing interface. A single-runtime deployment SHALL NOT offer a switch to an absent backend.

#### Scenario: Open a workspace without retired features

- **WHEN** the selected runtime does not provide installed or trial apps, API extensions, annotation replies, snippets, application audio controls, similar responses or text generator creation
- **THEN** the console omits their entry points and does not fetch their unavailable resources

#### Scenario: Preserve External Agents across a switch

- **GIVEN** the workspace has a registered external Agent
- **WHEN** a member switches runtimes and opens the External Agents tab
- **THEN** the same Agent and its connection status remain visible subject to the member's permissions
- **AND** disabling external execution prevents new calls while keeping management available
- **AND** a switch does not start a second copy of an in-flight call

### Requirement: Edit and trace compatible workflow drafts

The new version SHALL use the existing workflow and chatflow editor with a compact canvas. Changing the presentation SHALL preserve the original workflow representation. A change SHALL NOT silently replace a newer draft.

#### Scenario: Work directly on the compact canvas

- **WHEN** an author opens an existing workflow in the new version
- **THEN** they see equal-sized steps aligned in rows and columns, joined by orthogonal lines without arrowheads, with short labels on branches
- **AND** configuration details remain in the existing editor panels
- **AND** the author can select, move, connect and insert steps on the canvas and use the existing undo, test and publish controls

#### Scenario: Inspect and edit a container

- **WHEN** an author opens an iteration or loop on the compact canvas
- **THEN** the container occupies one step on the parent canvas and a dialog shows its internal graph
- **AND** the author can configure the container and its children with the existing editor, with the same permissions as on the parent canvas
- **AND** closing the dialog returns to the parent canvas without losing edits

#### Scenario: Edit a prompt and reopen in classic

- **WHEN** an author changes a prompt in the new studio, saves, tests the draft and returns to classic
- **THEN** the saved prompt is visible in classic and the draft can still run
- **AND** unedited nodes, edges, container relationships, comments, viewport and unknown fields are preserved

#### Scenario: Keep editing during a version switch

- **WHEN** another manager changes the workspace version while an author has an open editor
- **THEN** the open editor retains its current canvas, edits and run state until the author reloads or opens another application
- **AND** the author is notified of the change

#### Scenario: Trace a run in the existing editor

- **WHEN** an author tests the draft on the compact canvas
- **THEN** the run shows the active steps, results, failures and available usage information
