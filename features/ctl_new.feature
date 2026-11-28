@requirement-434-ctl-new
Feature: `deck -ctl new` creates a session and delivers its first prompt (SPEC §3.4)
  `-ctl new` creates and launches a session through the service the TUI's create
  dialog uses, prints the session's name and exits 0, with no TUI. A message
  after the options is the session's first prompt. An agent that takes a prompt
  on its command line (claude, codex, copilot, pi) gets it there, for that
  launch only; a shell has the message typed once its pane is alive. The message
  is never stored on the row, never written to the audit log and never sent
  again by a resume.

  Scenario: claude receives the message as its first prompt on its command line
    Given the fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "ask-claude" with the message "-fix \"it's\" $HOME and  more"
    Then deck exits with code 0
    And deck stdout contains "ask-claude"
    And the fake "claude" agent received "-fix \"it's\" $HOME and  more" as the first prompt of session "ask-claude"

  Scenario: codex receives the message as its first prompt on its command line
    Given the fake "codex" agent is on PATH for deck runs
    When I run deck -ctl new for a "codex" session named "ask-codex" with the message "summarise the repo"
    Then deck exits with code 0
    And deck stdout contains "ask-codex"
    And the fake "codex" agent received "summarise the repo" as the first prompt of session "ask-codex"

  Scenario: copilot receives the message as its first prompt on its command line
    Given the fake "copilot" agent is on PATH for deck runs
    When I run deck -ctl new for a "copilot" session named "ask-copilot" with the message "list the failing tests"
    Then deck exits with code 0
    And deck stdout contains "ask-copilot"
    And the fake "copilot" agent received "list the failing tests" as the first prompt of session "ask-copilot"

  Scenario: pi receives the message as its first prompt, a leading dash included
    Given the fake "pi" agent is on PATH for deck runs
    When I run deck -ctl new for a "pi" session named "ask-pi" with the message "review this diff"
    Then deck exits with code 0
    And deck stdout contains "ask-pi"
    And the fake "pi" agent received "review this diff" as the first prompt of session "ask-pi"

  Scenario: a shell has the message typed once its pane is alive
    When I run deck -ctl new for a "shell" session named "ask-shell" with the message "echo typed-by-deck"
    Then deck exits with code 0
    And deck stdout contains "ask-shell"
    And the pane of session "ask-shell" shows the line "typed-by-deck"

  Scenario: a message is not stored on the row and a resume does not send it again
    Given the fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "once-only" with the message "only on the first launch"
    Then deck exits with code 0
    And the fake "claude" agent received "only on the first launch" as the first prompt of session "once-only"
    And the state database session "once-only" has launch_args "[]"
    Given deck client "A" is started
    Then deck client "A" screen contains "resumable"
    When deck client "A" presses r on session "once-only"
    Then within one configured reconcile interval the audit log has 2 launch records for session "once-only"
    And the audit log's most recent launch argv for session "once-only" contains "--resume"
    And the audit log's most recent launch argv for session "once-only" does not contain "only on the first launch"
    And the private tmux session of "once-only" has ended
    And the fake "claude" agent received exactly one prompt in session "once-only"
    When deck client "A" exits cleanly

  Scenario: neither the audit log nor state.db holds the message text
    Given the fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "secret-ask" with the message "hunter2 is the launch codeword"
    Then deck exits with code 0
    And the fake "claude" agent received "hunter2 is the launch codeword" as the first prompt of session "secret-ask"
    And the audit log holds one launch record for session "secret-ask" that names the message length
    And the state database and the audit log never contain "hunter2 is the launch codeword"
    And the audit log's most recent launch argv for session "secret-ask" does not contain "hunter2"

  Scenario: a multi-line message for a shell is refused with exit 4 and creates nothing
    When I run deck -ctl new for a "shell" session named "two-lines" with the message "echo one\necho two"
    Then deck exits with code 4
    And deck stderr contains "deck -ctl new: "
    And deck stderr contains "bracketed paste"
    And no session "two-lines" was created

  Scenario: an unknown option is a usage error that creates nothing
    When I run deck with the arguments "-ctl new --agent shell --name odd --bogus" and a pipe on stdin
    Then deck exits with code 2
    And deck stderr contains "deck -ctl new: unknown option --bogus"
    And no session "odd" was created
