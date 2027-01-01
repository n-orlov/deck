@requirement-432-ctl-list-show
Feature: `deck -ctl list` and `deck -ctl show` (SPEC §3.4)
  `list` prints one line per session that is not deleted: name, agent, status,
  status source (`live` for a verdict the agent's hook reported, `sampled` for
  every other one) and cwd. `show <session>` prints the same fields for one
  session, addressed by its exact name or by `#<id>` as `list --json` reports
  it. `show` adds `input`, what the agent's input line holds (`unknown` here: no
  session has a live pane). `--json` prints exactly one JSON document, an array for `list` and an
  object for `show`. A deleted (tombstoned) session is in neither.

  Background:
    Given the state database holds these sessions:
      | id    | name    | agent  | status  | source | cwd           | permission | conversation | name_source | created |
      | id-a1 | alpha   | claude | idle    | hook   | /work/alpha   | safe       | conv-alpha   | user        | 1000    |
      | id-b2 | bravo   | shell  | running | probe  | /work/bravo   | safe       | -            | derived     | 2000    |
      | id-c3 | charlie | codex  | stopped | tmux   | /work/charlie | edits      | -            | harness     | 3000    |
      | id-d4 | delta   | pi     | idle    | hook   | /work/delta   | safe       | conv-delta   | user        | 4000    |
    And the state database session "delta" is deleted

  Scenario: list prints one line per live session with name, agent, status, source and cwd
    When I run deck with the arguments "-ctl list" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout has 3 lines
    And a deck stdout line has the fields "alpha,claude,idle,live,/work/alpha"
    And a deck stdout line has the fields "bravo,shell,running,sampled,/work/bravo"
    And a deck stdout line has the fields "charlie,codex,stopped,sampled,/work/charlie"
    And deck output does not contain "delta"

  Scenario: list --json is one array whose objects carry exactly the documented keys
    When I run deck with the arguments "-ctl list --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON array of 3 objects
    And every JSON object in deck stdout has exactly the keys "id,name,name_source,agent,status,status_source,cwd,permission,group,conversation_id,created_at"
    And the JSON object for session "alpha" has "id" equal to "id-a1"
    And the JSON object for session "alpha" has "name_source" equal to "user"
    And the JSON object for session "alpha" has "agent" equal to "claude"
    And the JSON object for session "alpha" has "status" equal to "idle"
    And the JSON object for session "alpha" has "status_source" equal to "live"
    And the JSON object for session "alpha" has "cwd" equal to "/work/alpha"
    And the JSON object for session "alpha" has "permission" equal to "safe"
    And the JSON object for session "alpha" has "conversation_id" equal to "conv-alpha"
    And the JSON object for session "alpha" has "created_at" equal to "1970-01-01T00:16:40.000Z"
    And the JSON object for session "bravo" has "name_source" equal to "derived"
    And the JSON object for session "bravo" has "status_source" equal to "sampled"
    And the JSON object for session "bravo" has "conversation_id" equal to null
    And the JSON object for session "charlie" has "permission" equal to "edits"
    And the JSON object for session "charlie" has "name_source" equal to "harness"
    And the JSON object for session "charlie" has "conversation_id" equal to null
    And deck output does not contain "delta"
    And deck output does not contain "id-d4"

  Scenario: show prints every field of one session addressed by name
    When I run deck with the arguments "-ctl show bravo" and a pipe on stdin
    Then deck exits with code 0
    And a deck stdout line has the fields "id:,id-b2"
    And a deck stdout line has the fields "name:,bravo"
    And a deck stdout line has the fields "name_source:,derived"
    And a deck stdout line has the fields "agent:,shell"
    And a deck stdout line has the fields "status:,running"
    And a deck stdout line has the fields "status_source:,sampled"
    And a deck stdout line has the fields "cwd:,/work/bravo"
    And a deck stdout line has the fields "permission:,safe"
    And a deck stdout line has the fields "group:"
    And a deck stdout line has the fields "conversation_id:,-"
    And a deck stdout line has the fields "created_at:,1970-01-01T00:33:20.000Z"
    And a deck stdout line has the fields "input:,unknown"
    And deck stdout has 12 lines

  Scenario: show --json is one object with the same keys, addressed by name or by #id
    When I run deck with the arguments "-ctl show alpha --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "id,name,name_source,agent,status,status_source,cwd,permission,group,conversation_id,created_at,input"
    And the JSON object for session "alpha" has "input" equal to "unknown"
    And the JSON object for session "alpha" has "status_source" equal to "live"
    And the JSON object for session "alpha" has "conversation_id" equal to "conv-alpha"
    When I run deck with the arguments "-ctl show #id-c3 --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And the JSON object for session "charlie" has "id" equal to "id-c3"
    And the JSON object for session "charlie" has "status_source" equal to "sampled"
    And the JSON object for session "charlie" has "conversation_id" equal to null

  Scenario: a deleted session is absent from show by name and by #id
    When I run deck with the arguments "-ctl show delta" and a pipe on stdin
    Then deck exits with code 3
    And deck stdout is empty
    And deck stderr contains "deck -ctl show: no session"
    When I run deck with the arguments "-ctl show #id-d4 --json" and a pipe on stdin
    Then deck exits with code 3
    And deck stdout is empty

  Scenario: list and show refuse a malformed call as usage, with nothing on stdout
    When I run deck with the arguments "-ctl show" and a pipe on stdin
    Then deck exits with code 2
    And deck stdout is empty
    And deck stderr contains "deck -ctl show:"
    When I run deck with the arguments "-ctl list extra" and a pipe on stdin
    Then deck exits with code 2
    And deck stdout is empty
