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

### Requirement: Edit and trace compatible workflow drafts

The new studio SHALL display workflow structure and execution progress and preserve the original workflow representation when saving supported edits. A change SHALL NOT silently replace a newer draft.

#### Scenario: Edit a prompt and reopen in classic

- **WHEN** an author changes a prompt in the new studio, saves, tests the draft and returns to classic
- **THEN** the saved prompt is visible in classic and the draft can still run
- **AND** unedited nodes, edges, container relationships, comments, viewport and unknown fields are preserved

#### Scenario: Inspect a run with unsupported editors

- **WHEN** a draft contains a node without a new editor
- **THEN** the author can inspect it without overwriting its configuration and can see how to edit it in classic
- **AND** a test run shows the active steps, results, failures and available usage information
