@requirement-434-ctl-new
Feature: `deck -ctl new` creates a session and delivers its first prompt (SPEC §3.4)
  `-ctl new` creates and launches a session through the service the TUI's create
  dialog uses, prints the session's name and exits 0, with no TUI. A message
  after the options is the session's first prompt. An agent that takes a prompt
  on its command line (claude, codex, copilot, pi, qwen, agy) gets it there, for that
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

  Scenario: qwen receives the message as its first prompt on its command line
    Given the fake "qwen" agent is on PATH for deck runs
    When I run deck -ctl new for a "qwen" session named "ask-qwen" with the message "explain the build"
    Then deck exits with code 0
    And deck stdout contains "ask-qwen"
    And the fake "qwen" agent received "explain the build" as the first prompt of session "ask-qwen"

  Scenario: agy receives the message as its first prompt on its command line
    Given the fake "agy" agent is on PATH for deck runs
    When I run deck -ctl new for a "agy" session named "ask-agy" with the message "explain the tests"
    Then deck exits with code 0
    And deck stdout contains "ask-agy"
    And the fake "agy" agent received "explain the tests" as the first prompt of session "ask-agy"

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

  Scenario: --json prints one JSON document naming the created session
    When I run deck -ctl new for a "shell" session named "json-made" with the arguments "--json"
    Then deck exits with code 0
    And the deck stdout JSON object has "name" equal to "json-made"
    And the deck stdout JSON object has "agent" equal to "shell"
    And the deck stdout JSON object has "cwd" equal to the new-session directory
    And the state database session "json-made" has the id the deck stdout JSON object names

  Scenario: --wait --json for a shell names the session and its outcome
    When I run deck -ctl new for a "shell" session named "json-waited" with the arguments "--wait --json"
    Then deck exits with code 0
    And the deck stdout JSON object has "name" equal to "json-waited"
    And the deck stdout JSON object has "outcome" equal to "idle"

  Scenario: --wait exits 0 only after the agent's first turn has ended
    Given the long-running fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "turn-waited" with the arguments "--wait 'summarise the repo'" and the agent fires "Stop" once the session is running
    Then deck exits with code 0
    And deck stdout is exactly "turn-waited\n"
    And the state database session "turn-waited" has status "idle"

  Scenario: --wait does not end on an idle row its first turn has not earned
    Given the long-running fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "turn-idle-early" with the arguments "--wait 'summarise the repo'" and the agent fires "SessionStart" which leaves the session idle, then "Stop"
    Then deck exits with code 0
    And deck stdout is exactly "turn-idle-early\n"
    And the state database session "turn-idle-early" has status "idle"

  Scenario: --wait exits 6 on claude's folder-trust dialog and deck does not answer it
    Given the fake "claude" agent that shows the folder-trust dialog is on PATH for deck runs
    And the deck config probes and captures agent panes every second
    When I run deck -ctl new for a "claude" session named "untrusted" with the arguments "--wait --timeout 30s 'summarise the repo'"
    Then deck exits with code 6
    And deck stdout is exactly "untrusted\n"
    And deck stderr contains "deck does not answer the dialog: open the session to answer it"
    And the state database session "untrusted" has probe status "waiting" with reason "folder trust"
    And the pane of session "untrusted" shows the line " ❯ No, exit"
    When I run deck with the arguments "-ctl list" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout lists "untrusted" as agent "claude", status "waiting", source "sampled" in the new-session directory
    When I run deck with the arguments "-ctl wait untrusted" and a pipe on stdin
    Then deck exits with code 6
    And deck stderr contains "deck does not answer the dialog: open the session to answer it"
    And the fake "claude" agent's folder-trust dialog received no key

  Scenario: answer --wait accepts claude's folder-trust dialog and ends once the first message has run
    Given the fake "claude" agent that shows the folder-trust dialog, then holds after SessionStart, is on PATH for deck runs
    And the deck config probes and captures agent panes every second
    When I run deck -ctl new for a "claude" session named "trusted-later" with the arguments "--wait --timeout 30s 'summarise the repo'"
    Then deck exits with code 6
    And deck stderr contains "-ctl answer"
    When I run deck with the arguments "-ctl answer trusted-later --wait --timeout 60s 'Yes, I trust this folder'" and a pipe on stdin, releasing the fake "claude" agent session "trusted-later" holds once deck is still waiting after 4000 ms
    Then deck exits with code 0
    And deck stdout is exactly "trusted-later: idle\n"
    And the pane of session "trusted-later" shows the line "fake-claude hook fired: Stop"
    And the state database session "trusted-later" has status "idle"
    And the fake "claude" agent's folder-trust dialog received one Down and one Enter

  Scenario: --wait --print waits out an idle row before printing the reply
    Given the long-running fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "print-idle-early" with the arguments "--wait --print 'one more task'" and the agent fires "SessionStart" which leaves the session idle, then "Stop"
    Then deck exits with code 0
    And deck stdout is exactly "print-idle-early\nfake-claude reply to: one more task\n"

  Scenario: --wait --print --json ends on the pane probe when the turn's hooks never reach deck
    Given the long-running fake "codex" agent whose prompt and stop hooks never reach deck is on PATH for deck runs
    And the deck config probes and captures agent panes every second
    When I run deck -ctl new for a "codex" session named "hookless-json" with the arguments "--wait --print --timeout 10s --json sample" and the agent's pane ends its turn once the session is running
    Then deck exits with code 0
    And the deck stdout JSON object has "name" equal to "hookless-json"
    And the deck stdout JSON object has "outcome" equal to "idle"
    And the deck stdout JSON object has "reply" equal to "fake-codex reply to: sample"
    And the state database holds no event whose kind starts with "user_prompt"

  Scenario: --wait --print ends on the pane probe when the turn's hooks never reach deck
    Given the long-running fake "codex" agent whose prompt and stop hooks never reach deck is on PATH for deck runs
    And the deck config probes and captures agent panes every second
    When I run deck -ctl new for a "codex" session named "hookless-print" with the arguments "--wait --print 'list the files'" and the agent's pane ends its turn once the session is running
    Then deck exits with code 0
    And deck stdout is exactly "hookless-print\nfake-codex reply to: list the files\n"
    And the state database session "hookless-print" has status "idle"

  Scenario: a pane still running when --timeout passes is exit 5 though no turn hook came
    Given the long-running fake "codex" agent whose prompt and stop hooks never reach deck is on PATH for deck runs
    And the deck config probes and captures agent panes every second
    When I run deck -ctl new for a "codex" session named "hookless-busy" with the arguments "--wait --timeout 5s --json 'keep going'"
    Then deck exits with code 5
    And the deck stdout JSON object has "outcome" equal to "timeout"
    And the deck stdout JSON object has "status" equal to "running"

  Scenario: --wait --print ends on the written reply once the pane reads idle, when no turn hook reaches deck
    Given the long-running fake "claude" agent whose prompt and stop hooks never reach deck is on PATH for deck runs
    And the deck config probes and captures agent panes every second, the fake agent rendering the claude probe corpus
    When I run deck -ctl new for a "claude" session named "hookless-fast" with the arguments "--wait --print --timeout 10s 'quick one'" and the agent's pane shows "idle-altscreen.txt" once the session is created
    Then deck exits with code 0
    And deck stdout is exactly "hookless-fast\nfake-claude reply to: quick one\n"
    And the state database holds no event whose kind starts with "user_prompt"

  Scenario: --wait does not take a probe's idle after the prompt hook for the end of the turn
    Given the long-running fake "claude" agent that writes its reply only when its Stop hook fires is on PATH for deck runs
    And the deck config probes and captures agent panes every second, the fake agent rendering the claude probe corpus
    When I run deck -ctl new for a "claude" session named "stale-footer" with the arguments "--wait --print 'one more task'" and the agent's pane shows "idle-altscreen.txt" once the session is running, then the agent fires "Stop" once deck has waited 3 seconds on the idle row
    Then deck exits with code 0
    And deck stdout is exactly "stale-footer\nfake-claude reply to: one more task\n"

  Scenario: --wait ends on the written reply when the prompt hook came and the stop hook and any working sample were missed
    Given the long-running fake "claude" agent whose stop hook never reaches deck is on PATH for deck runs
    And the deck config probes and captures agent panes every second, the fake agent rendering the claude probe corpus
    When I run deck -ctl new for a "claude" session named "stopless-json" with the arguments "--wait --json --timeout 15s 'quick turn'" and the agent's pane shows "idle-altscreen.txt" once the session is created
    Then deck exits with code 0
    And the deck stdout JSON object has "outcome" equal to "idle"
    And the deck stdout JSON object has "status" equal to "idle"

  Scenario: --wait --print after a missed stop hook prints the reply as read does
    Given the long-running fake "claude" agent whose stop hook never reaches deck is on PATH for deck runs
    And the deck config probes and captures agent panes every second, the fake agent rendering the claude probe corpus
    When I run deck -ctl new for a "claude" session named "stopless-print" with the arguments "--wait --print --timeout 15s 'another quick turn'" and the agent's pane shows "idle-altscreen.txt" once the session is created
    Then deck exits with code 0
    And deck stdout is exactly "stopless-print\nfake-claude reply to: another quick turn\n"
    And the state database session "stopless-print" has status "idle"
    When I run deck with the arguments "-ctl read stopless-print" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "fake-claude reply to: another quick turn\n"

  Scenario: --wait ends on a hookless claude pane once it settles after working
    Given the long-running fake "claude" agent whose prompt and stop hooks never reach deck is on PATH for deck runs
    And the deck config probes and captures agent panes every second, the fake agent rendering the claude probe corpus
    When I run deck -ctl new for a "claude" session named "hookless-worked" with the arguments "--wait --json --timeout 15s 'take a while'" and the agent's pane shows "running-no-shell.txt" while the session is starting, then "idle-altscreen.txt" once deck has waited 3 seconds
    Then deck exits with code 0
    And the deck stdout JSON object has "outcome" equal to "idle"
    And the deck stdout JSON object has "status" equal to "idle"

  Scenario: --wait --json reports the turn's outcome in the document
    Given the long-running fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "turn-json" with the arguments "--wait --json -m 'one more task'" and the agent fires "Stop" once the session is running
    Then deck exits with code 0
    And the deck stdout JSON object has "name" equal to "turn-json"
    And the deck stdout JSON object has "status" equal to "idle"
    And the deck stdout JSON object has "outcome" equal to "idle"

  Scenario: --wait --print prints the agent's reply after the session's name
    Given the long-running fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "print-turn" with the arguments "--wait --print 'summarise the repo'" and the agent fires "Stop" once the session is running
    Then deck exits with code 0
    And deck stdout is exactly "print-turn\nfake-claude reply to: summarise the repo\n"
    And the state database session "print-turn" has status "idle"

  Scenario: --wait --print --json carries the reply in the document
    Given the long-running fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "print-json" with the arguments "--wait --print --json 'one more task'" and the agent fires "Stop" once the session is running
    Then deck exits with code 0
    And deck stdout is one JSON object
    And the deck stdout JSON object has "outcome" equal to "idle"
    And the deck stdout JSON object has "reply" equal to "fake-claude reply to: one more task"

  Scenario: --print without --wait is a usage error that creates nothing
    Given the fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "print-alone" with the arguments "--print 'summarise the repo'"
    Then deck exits with code 2
    And deck stdout is empty
    And deck stderr contains "--print needs --wait"
    And no session "print-alone" was created

  Scenario: --attach attaches to the session once the message has been delivered
    When I run deck -ctl new for a "shell" session named "attached-shell" with the arguments "--attach 'echo typed-then-attached'" on a terminal and detach once the session is attached
    Then deck exits with code 0
    And deck stdout contains "attached-shell"
    And the pane of session "attached-shell" shows the line "typed-then-attached"

  Scenario: --attach without a terminal is a usage error that creates nothing
    When I run deck -ctl new for a "shell" session named "no-tty" with the arguments "--attach"
    Then deck exits with code 2
    And deck stderr contains "deck -ctl new: --attach needs a terminal"
    And no session "no-tty" was created

  Scenario: --attach with --json is a usage error that creates nothing
    When I run deck -ctl new for a "shell" session named "attach-json" with the arguments "--attach --json"
    Then deck exits with code 2
    And deck stderr contains "--attach and --json cannot be combined"
    And no session "attach-json" was created

  Scenario: a positional message without a dash needs no -- argument
    Given the fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "positional" with the arguments "'a plain positional message'"
    Then deck exits with code 0
    And the fake "claude" agent received "a plain positional message" as the first prompt of session "positional"

  Scenario: -m delivers its text as the first prompt
    Given the fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "dash-m" with the arguments "-m 'text from the m option'"
    Then deck exits with code 0
    And the fake "claude" agent received "text from the m option" as the first prompt of session "dash-m"

  Scenario: a - argument reads the message from stdin, dropping one trailing newline
    Given the fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "from-dash" with the arguments "-" and the stdin "line one\nline two\n"
    Then deck exits with code 0
    And the fake "claude" agent received "line one\nline two" as the first prompt of session "from-dash"

  Scenario: a stdin that is not a terminal is the message when no other source is given
    Given the fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "from-pipe" with the arguments "" and the stdin "piped in\n"
    Then deck exits with code 0
    And the fake "claude" agent received "piped in" as the first prompt of session "from-pipe"

  Scenario: a stdin message is typed into a shell like any other
    When I run deck -ctl new for a "shell" session named "pipe-shell" with the arguments "-" and the stdin "echo typed-from-stdin\n"
    Then deck exits with code 0
    And the pane of session "pipe-shell" shows the line "typed-from-stdin"

  Scenario: an argument and -m together are exit 2 and create nothing
    When I run deck -ctl new for a "shell" session named "two-sources" with the arguments "-m first second"
    Then deck exits with code 2
    And deck stderr contains "deck -ctl new: a message comes from one source only"
    And no session "two-sources" was created

  Scenario: -m and a piped - together are exit 2 and create nothing
    When I run deck -ctl new for a "shell" session named "m-and-dash" with the arguments "-m first -" and the stdin "second"
    Then deck exits with code 2
    And deck stderr contains "a message comes from one source only"
    And no session "m-and-dash" was created

  Scenario: a message over 64 KiB is exit 2 and creates nothing
    When I run deck -ctl new for a "shell" session named "too-long" with the arguments "-" and a stdin of 65537 bytes
    Then deck exits with code 2
    And deck stderr contains "deck -ctl new: the message is over the 64 KiB limit"
    And no session "too-long" was created

  Scenario: an empty message is a plain detached create with no first prompt
    Given the fake "claude" agent is on PATH for deck runs
    When I run deck -ctl new for a "claude" session named "no-message" with the arguments "-m ''"
    Then deck exits with code 0
    And deck stdout is exactly "no-message\n"
    And the state database session "no-message" has launch_args "[]"
    And the audit log's most recent launch argv for session "no-message" does not contain "initial message"
