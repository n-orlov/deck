@requirement-439-ctl-lifecycle
Feature: `deck -ctl resume`, `stop`, `rename` and `delete` act through the TUI's service paths, with no TUI (SPEC §3.4)
  `resume` is the TUI's `r`, `stop` its `x`, `rename` its rename dialog (so the new
  name is pushed into a running agent that takes one) and `delete` its `dd`: a
  tombstone that the next open of the profile reaps once the delete grace window has
  passed. `delete` asks before it deletes: `--yes` answers for a script, a terminal on
  stdin is asked `delete "<name>". [y/N]` and only `y` agrees, and a pipe without
  `--yes` is a usage error that deletes nothing. A state refusal is exit 4. Every
  session here is created by `-ctl new` around the long-running fake claude agent.

  Background:
    Given the long-running fake "claude" agent is on PATH for deck runs

  Scenario: resume relaunches a stopped session through the normal resume path
    Given a claude session "gone" is created and set to the status "idle"
    And the session "gone" is stopped: its pane is killed and its launch lease cleared
    When I run deck with the arguments "-ctl resume gone" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "gone: resumed"
    And the tmux session of "gone" is up
    And the state database session "gone" is not stopped

  Scenario: resume of a running session is refused with exit 4 and changes nothing
    Given a claude session "busy" is created and set to the status "running"
    When I run deck with the arguments "-ctl resume busy" and a pipe on stdin
    Then deck exits with code 4
    And deck stdout is empty
    And deck stderr contains "deck -ctl resume: "
    And deck stderr contains "running"
    And the state database session "busy" has status "running"

  Scenario: stop kills the pane of a running session and leaves it stopped and resumable
    Given a claude session "busy" is created and set to the status "running"
    When I run deck with the arguments "-ctl stop busy" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "busy: stopped"
    And the private tmux session of "busy" has ended
    And the state database session "busy" has status "stopped"
    And the state database session "busy" has an event of kind "killed" with reason containing "killed by user"

  Scenario: stop of a stopped session is refused with exit 4
    Given a claude session "gone" is created and set to the status "idle"
    And the session "gone" is stopped: its pane is killed and its launch lease cleared
    When I run deck with the arguments "-ctl stop gone" and a pipe on stdin
    Then deck exits with code 4
    And deck stdout is empty
    And deck stderr contains "already stopped"

  Scenario: rename reaches the harness through the name push
    Given a claude session "pushme" is created and set to the status "idle"
    When I run deck with the arguments "-ctl rename pushme pushedtitle" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "pushme: renamed to pushedtitle"
    And the state database session "pushedtitle" has name source "user"
    And the state database session "pushedtitle" has an event of kind "renamed" with reason containing "user"
    And the fake "claude" transcript of session "pushedtitle" has a "custom-title" record titled "pushedtitle"

  Scenario: rename of a session that matches nothing is exit 3
    When I run deck with the arguments "-ctl rename nosuch other" and a pipe on stdin
    Then deck exits with code 3
    And deck stdout is empty

  Scenario: delete --yes tombstones the row and the next open reaps it
    Given a claude session "doomed" is created and set to the status "idle"
    When I run deck with the arguments "-ctl delete doomed --yes" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "doomed: deleted"
    And the private tmux session of "doomed" has ended
    And the state database session "doomed" is tombstoned
    When I run deck with the arguments "-ctl show doomed" and a pipe on stdin
    Then deck exits with code 3
    When 400 milliseconds pass
    And deck client "A" is started with a short delete grace window
    Then the state database session "doomed" is reaped
    When deck client "A" exits cleanly

  Scenario: delete without --yes on a pipe is exit 2 and deletes nothing
    Given a claude session "keep" is created and set to the status "idle"
    When I run deck with the arguments "-ctl delete keep" and a pipe on stdin
    Then deck exits with code 2
    And deck stdout is empty
    And deck stderr contains "--yes"
    And the state database session "keep" is not tombstoned
    And the state database session "keep" has status "idle"

  Scenario: delete on a terminal asks and proceeds on y
    Given a claude session "ask" is created and set to the status "idle"
    When I run deck with the arguments "-ctl delete ask" and a terminal on stdin where the answer "y" is typed
    Then deck exits with code 0
    And deck stderr contains "delete \"ask\". [y/N]"
    And deck stdout contains "ask: deleted"
    And the state database session "ask" is tombstoned

  Scenario: delete on a terminal does nothing for any other answer
    Given a claude session "ask" is created and set to the status "idle"
    When I run deck with the arguments "-ctl delete ask" and a terminal on stdin where the answer "yes" is typed
    Then deck exits with code 1
    And deck stdout is empty
    And deck stderr contains "delete \"ask\". [y/N]"
    And the state database session "ask" is not tombstoned
    And the state database session "ask" has status "idle"

  Scenario: resume --json prints one JSON document
    Given a claude session "gone" is created and set to the status "idle"
    And the session "gone" is stopped: its pane is killed and its launch lease cleared
    When I run deck with the arguments "-ctl resume gone --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,id,status,action"
    And the deck stdout JSON object has "session" equal to "gone"
    And the deck stdout JSON object has "action" equal to "resumed"

  Scenario: stop --json prints one JSON document
    Given a claude session "busy" is created and set to the status "running"
    When I run deck with the arguments "-ctl stop busy --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,id,status,action"
    And the deck stdout JSON object has "session" equal to "busy"
    And the deck stdout JSON object has "status" equal to "stopped"
    And the deck stdout JSON object has "action" equal to "stopped"

  Scenario: rename --json prints one JSON document
    Given a claude session "oldname" is created and set to the status "idle"
    When I run deck with the arguments "-ctl rename oldname newname --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,id,status,action,previous,pushed"
    And the deck stdout JSON object has "session" equal to "newname"
    And the deck stdout JSON object has "previous" equal to "oldname"
    And the deck stdout JSON object has "action" equal to "renamed"

  Scenario: delete --json prints one JSON document
    Given a claude session "doomed" is created and set to the status "idle"
    When I run deck with the arguments "-ctl delete doomed --yes --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,id,status,action"
    And the deck stdout JSON object has "session" equal to "doomed"
    And the deck stdout JSON object has "action" equal to "deleted"
