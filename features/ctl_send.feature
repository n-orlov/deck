@requirement-437-ctl-send
Feature: `deck -ctl send` types a message into a session by its state, with no TUI (SPEC §3.4)
  `send <session> <message>` types the message and one submit keystroke into the
  session's pane. It is accepted from `idle` and from `error`; from `running` and
  `starting` it is refused (exit 4) unless `--wait`, which sends once the session
  is idle; `waiting` is always refused (exit 4, or exit 6 when it came up during
  `--wait`); `stopped` is refused (exit 4) unless `--resume`, which resumes the
  session through the normal resume path, waits for idle and then sends. Every
  session here is created by `-ctl new` around the long-running fake claude agent,
  which records each line typed into its pane in its transcript, in the order it
  reads them, and fires the UserPromptSubmit hook deck injected.

  Background:
    Given the long-running fake "claude" agent is on PATH for deck runs

  Scenario: a message to an idle session is accepted and typed
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm hello" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "calm: sent"
    And the fake "claude" agent received "hello" as the first prompt of session "calm"
    And the fake "claude" agent received exactly one prompt in session "calm"
    And the state database session "calm" reaches the status "running"

  Scenario: a message to an errored session is accepted and the session leaves error
    Given a claude session "oops" is created and set to the status "error"
    When I run deck with the arguments "-ctl send oops again" and a pipe on stdin
    Then deck exits with code 0
    And the fake "claude" agent received "again" as the first prompt of session "oops"
    And the state database session "oops" reaches the status "running"

  Scenario: a row a probe left on running recovers from an idle footer with a background shell, and the message is delivered
    Given probe fixture agents for attach-scroll are configured
    And a claude session "stuck" is created and no hook fires for it
    And deck client "A" is started
    When fake agent session "stuck" renders golden fixture "claude/running-shell.txt"
    Then the state database session "stuck" has probe status "running" with reason "working indicator"
    When fake agent session "stuck" renders golden fixture "claude/idle-shell-manual.txt"
    Then the state database session "stuck" has probe status "idle" with reason "idle footer"
    When I run deck with the arguments "-ctl send stuck hello" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "stuck: sent"
    And the fake "claude" agent received "hello" as the first prompt of session "stuck"
    And deck client "A" exits cleanly

  Scenario: a running session refuses the message with exit 4 and nothing is typed
    Given a claude session "busy" is created and set to the status "running"
    When I run deck with the arguments "-ctl send busy hello" and a pipe on stdin
    Then deck exits with code 4
    And deck stdout is empty
    And deck stderr contains "deck -ctl send: "
    And deck stderr contains "running"
    And deck typed nothing into the session "busy"
    And the state database session "busy" has status "running"

  Scenario: a starting session refuses the message with exit 4 and nothing is typed
    Given a claude session "boot" is created and set to the status "starting"
    When I run deck with the arguments "-ctl send boot hello" and a pipe on stdin
    Then deck exits with code 4
    And deck stdout is empty
    And deck stderr contains "starting"
    And deck typed nothing into the session "boot"

  Scenario: --wait on a running session types the message only after the session is idle
    Given a claude session "busy" is created and set to the status "running"
    When I run deck with the arguments "-ctl send busy --wait --timeout 30s hello" and a pipe on stdin while the session "busy" is set to "idle" by its hook after 1500 ms, with no prompt recorded by its fake agent until then
    Then deck exits with code 0
    And deck stdout contains "busy: sent"
    And the fake "claude" agent received "hello" as the first prompt of session "busy"
    And the fake "claude" agent received exactly one prompt in session "busy"

  Scenario: --wait on a starting session types the message only after the session is idle
    Given a claude session "boot" is created and set to the status "starting"
    When I run deck with the arguments "-ctl send boot --wait --timeout 30s hello" and a pipe on stdin while the session "boot" is set to "idle" by its hook after 1500 ms, with no prompt recorded by its fake agent until then
    Then deck exits with code 0
    And the fake "claude" agent received "hello" as the first prompt of session "boot"
    And the fake "claude" agent received exactly one prompt in session "boot"

  Scenario: --wait that meets waiting exits 6 and nothing is typed
    Given a claude session "busy" is created and set to the status "running"
    When I run deck with the arguments "-ctl send busy --wait --timeout 30s hello" and a pipe on stdin while the session "busy" is set to "waiting" by its hook after 1500 ms, with no prompt recorded by its fake agent until then
    Then deck exits with code 6
    And deck stdout is empty
    And deck stderr contains "waiting"
    And deck typed nothing into the session "busy"

  Scenario: --wait that outlasts --timeout exits 5 and nothing is typed
    Given a claude session "busy" is created and set to the status "running"
    When I run deck with the arguments "-ctl send busy --wait --timeout 1500ms hello" and a pipe on stdin
    Then deck exits with code 5
    And deck stderr contains "timed out"
    And deck typed nothing into the session "busy"

  Scenario: a waiting session refuses the message with exit 4, with or without --wait
    Given a claude session "ask" is created and set to the status "waiting"
    When I run deck with the arguments "-ctl send ask hello" and a pipe on stdin
    Then deck exits with code 4
    And deck stdout is empty
    And deck stderr contains "waiting"
    When I run deck with the arguments "-ctl send ask --wait hello" and a pipe on stdin
    Then deck exits with code 4
    And deck stdout is empty
    And deck typed nothing into the session "ask"

  Scenario: a stopped session refuses the message with exit 4
    Given a claude session "gone" is created and set to the status "idle"
    And the session "gone" is stopped: its pane is killed and its launch lease cleared
    When I run deck with the arguments "-ctl send gone hello" and a pipe on stdin
    Then deck exits with code 4
    And deck stdout is empty
    And deck stderr contains "stopped"
    And the state database session "gone" has status "stopped"

  Scenario: --resume resumes a stopped session through the normal path, waits for idle and then sends
    Given a claude session "gone" is created and set to the status "idle"
    And the session "gone" is stopped: its pane is killed and its launch lease cleared
    When I run deck with the arguments "-ctl send gone --resume --timeout 30s hello" and a pipe on stdin while the fake agent of session "gone" fires "SessionStart" once the session is starting, with no prompt recorded until then
    Then deck exits with code 0
    And deck stdout contains "gone: sent"
    And the launch lease of session "gone" is held by a launch
    And the fake "claude" agent received "hello" as the first prompt of session "gone"
    And the fake "claude" agent received exactly one prompt in session "gone"

  Scenario: send --json prints one JSON document
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm hello --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,id,status,bytes"
    And the deck stdout JSON object has "session" equal to "calm"
    And the deck stdout JSON object has "status" equal to "idle"

  Scenario: a multi-line message arrives as one bracketed paste followed by one submit
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm -m 'first line\nsecond line\nthird line'" and the stdin ""
    Then deck exits with code 0
    And deck stdout contains "calm: sent"
    And the fake "claude" agent received "first line\nsecond line\nthird line" as one pasted prompt followed by one submit in session "calm"

  Scenario: a one-line message is also one paste and one submit
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm hello" and a pipe on stdin
    Then deck exits with code 0
    And the fake "claude" agent received "hello" as one pasted prompt followed by one submit in session "calm"

  Scenario: a multi-line message to an agent without bracketed paste is refused with exit 4
    Given a shell session "plain" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send plain -m 'echo multi-aaa\necho multi-bbb'" and the stdin ""
    Then deck exits with code 4
    And deck stdout is empty
    And deck stderr contains "bracketed paste"
    And deck typed nothing into the shell session "plain": its pane never shows "multi-aaa"

  Scenario: -m is a message source
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm -m 'from the m option'" and the stdin ""
    Then deck exits with code 0
    And the fake "claude" agent received "from the m option" as one pasted prompt followed by one submit in session "calm"

  Scenario: a - argument reads the message from stdin, dropping one trailing newline
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm -" and the stdin "line one\nline two\n"
    Then deck exits with code 0
    And the fake "claude" agent received "line one\nline two" as one pasted prompt followed by one submit in session "calm"

  Scenario: a stdin that is not a terminal is the message when no other source is given
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm" and the stdin "piped in\n"
    Then deck exits with code 0
    And the fake "claude" agent received "piped in" as one pasted prompt followed by one submit in session "calm"

  Scenario: an argument and -m together are exit 2 and nothing is typed
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm -m first second" and a pipe on stdin
    Then deck exits with code 2
    And deck stdout is empty
    And deck stderr contains "a message comes from one source only"
    And deck typed nothing into the session "calm"

  Scenario: -m and a piped - together are exit 2 and nothing is typed
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm -m first -" and the stdin "second"
    Then deck exits with code 2
    And deck stderr contains "a message comes from one source only"
    And deck typed nothing into the session "calm"

  Scenario: an empty message is exit 2 and nothing is typed
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm -m ''" and the stdin ""
    Then deck exits with code 2
    And deck stdout is empty
    And deck stderr contains "the message is empty"
    And deck typed nothing into the session "calm"

  Scenario: a message over 64 KiB is exit 2 and nothing is typed
    Given a claude session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm -" and a stdin of 65537 bytes
    Then deck exits with code 2
    And deck stdout is empty
    And deck stderr contains "the message is over the 64 KiB limit"
    And deck typed nothing into the session "calm"

  Scenario: a multi-line message reaches qwen as one prompt
    Given the long-running fake "qwen" agent is on PATH for deck runs
    And a qwen session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm -m 'first line\nsecond line\nthird line'" and the stdin ""
    Then deck exits with code 0
    And deck stdout contains "calm: sent"
    And the fake "qwen" agent received "first line\nsecond line\nthird line" as one pasted prompt followed by one submit in session "calm"

  Scenario: a multi-line message reaches agy as one prompt
    Given the long-running fake "agy" agent is on PATH for deck runs
    And a agy session "calm" is created and set to the status "idle"
    When I run deck with the arguments "-ctl send calm -m 'first line\nsecond line\nthird line'" and the stdin ""
    Then deck exits with code 0
    And deck stdout contains "calm: sent"
    And the fake "agy" agent received "first line\nsecond line\nthird line" as one pasted prompt followed by one submit in session "calm"

  Scenario: a qwen row stored as idle whose pane shows a permission dialog refuses the message
    Given the fake "qwen" agent drawing its screen is on PATH for deck runs
    And a qwen session "ask" is created and set to the status "idle"
    When the fake qwen of session "ask" is told {"command":"dialog","kind":"permission","quiet":true}
    Then the private tmux pane for session "ask" shows "Waiting for user confirmation"
    And the state database session "ask" has status "idle"
    When I run deck with the arguments "-ctl send ask hello" and a pipe on stdin
    Then deck exits with code 4
    And deck stdout is empty
    And deck stderr contains "waiting for an answer"
    And the state database session "ask" has status "idle"
    And deck typed nothing into the session "ask"

  Scenario: an agy row stored as idle whose pane shows a permission dialog refuses the message
    Given the fake "agy" agent drawing its screen is on PATH for deck runs
    And a agy session "ask" is created and set to the status "idle"
    When the fake agy of session "ask" is told {"command":"dialog","kind":"permission","quiet":true}
    Then the private tmux pane for session "ask" shows "Run this command?"
    And the state database session "ask" has status "idle"
    When I run deck with the arguments "-ctl send ask hello" and a pipe on stdin
    Then deck exits with code 4
    And deck stdout is empty
    And deck stderr contains "waiting for an answer"
    And the state database session "ask" has status "idle"
    And deck typed nothing into the session "ask"
