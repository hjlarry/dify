# Coverage gaps: Knowledge Agent Access

Scenarios of this capability that no test in this repository fully verifies. A scenario that is
not listed here is referenced by at least one test (`spec: knowledge-agent-access/<scenario>`);
`scripts/check_openspec_coverage.py` fails when this list and the tests disagree, and
`--report` prints the full scenario-to-test table.

- `untested`: no automated test. The note says what is missing.
- `partial`: a test references the scenario but does not assert the part named in the note.

| Scenario                                   | Status   | Note                                                                                       |
| ------------------------------------------ | -------- | ------------------------------------------------------------------------------------------ |
| No connections yet                         | untested | Empty state text not asserted                                                              |
| Approve chosen knowledge bases             | partial  | No test with a real agent and browser                                                      |
| What the consent page says                 | partial  | That the workspace is shown is not asserted                                                |
| Nothing chosen yet                         | partial  | The disabled state before a choice is not asserted on its own                              |
| Member of one workspace                    | untested | Neither the workspace selector nor switching workspace on the consent page is tested       |
| Pick another workspace                     | untested | Switching workspace on the consent page is not tested                                      |
| A chosen knowledge base became unavailable | partial  | The consent page's own rendering of the refusal is not asserted                            |
| Name and expiration choices                | partial  | API tested at 1 and 7 days. The matching Web choices are not asserted.                     |
| The token dialog                           | partial  | That a click outside does not close the dialog is not asserted                             |
| Connection ended while being edited        | partial  | Web message for this failure not asserted                                                  |
| What a connection shows                    | partial  | The newest-first order is not asserted                                                     |
| Non-admin                                  | partial  | Web hiding of the section for non-admins not asserted on its own                           |
| Reading a long document                    | partial  | Go API follows the cursor across two fixture pages. A live KnowledgeFS worker is not exercised here.|
| Never used                                 | untested | "Not used yet" label not asserted                                                          |
