@status-agy-hooks
Feature: Antigravity CLI hook status truth
  fake-agy runs, inside its real pane, the hooks of the file deck wrote in the
  directory it added with --add-dir (R495, R496, SPEC §8.6). agy fires no hook
  at launch: the first prompt mints the conversation id and brings the first one.

  Scenario: A full turn records the conversation, runs and goes idle, and stores no prompt
    Given a long-running fake "agy" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates agy session "agy turn" with permission profile "safe"
    Then the private tmux pane for session "agy turn" shows "fake-agy conversation: new"
    And the audit log's most recent launch argv for session "agy turn" contains "--add-dir"

    When the fake agy of session "agy turn" is told {"command":"prompt","text":"unique-agy-message-9c2b","hold":true}
    Then the state database session "agy turn" has hook status "running" with reason ""
    And within one configured reconcile interval deck client "A" screen contains "running"
    And session "agy turn" has a "session_start" event
    And session "agy turn" has a "user_prompt_submitted" event
    And the conversation id of session "agy turn" is remembered

    When the fake agy of session "agy turn" is told {"command":"stop"}
    Then the state database session "agy turn" has hook status "idle" with reason ""
    And session "agy turn" has a "stop" event
    And no stored event and no deck log holds the prompt "unique-agy-message-9c2b"
    When deck client "A" exits cleanly

  Scenario: The row follows the new conversation id of the prompt after /clear
    Given a long-running fake "agy" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates agy session "agy clears" with permission profile "safe"
    Then the private tmux pane for session "agy clears" shows "fake-agy conversation: new"
    When the fake agy of session "agy clears" is told {"command":"prompt","text":"first"}
    Then the state database session "agy clears" has hook status "idle" with reason ""
    And the conversation id of session "agy clears" is remembered

    When "/clear" is typed into the agy pane of session "agy clears"
    Then the private tmux pane for session "agy clears" shows "fake-agy conversation cleared"
    When the fake agy of session "agy clears" is told {"command":"prompt","text":"again","hold":true}
    Then session "agy clears" has moved on to another conversation id
    And the state database session "agy clears" has hook status "running" with reason ""
    When the fake agy of session "agy clears" is told {"command":"stop"}
    Then the state database session "agy clears" has hook status "idle" with reason ""
    When deck client "A" exits cleanly

  Scenario: A resumed conversation is named to agy and its first prompt runs again
    Given a long-running fake "agy" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates agy session "agy resumes" with permission profile "safe"
    Then the private tmux pane for session "agy resumes" shows "fake-agy conversation: new"
    When the fake agy of session "agy resumes" is told {"command":"prompt","text":"first"}
    Then the state database session "agy resumes" has hook status "idle" with reason ""
    And the conversation id of session "agy resumes" is remembered

    When "/quit" is typed into the agy pane of session "agy resumes"
    Then the state database session "agy resumes" reaches the status "stopped"
    When deck client "A" presses r on session "agy resumes"
    Then within one configured reconcile interval the audit log has 2 launch records for session "agy resumes"
    And the audit log's most recent launch argv for session "agy resumes" contains "--conversation="
    And the audit log's most recent launch argv for session "agy resumes" contains its remembered conversation id
    And the private tmux pane for session "agy resumes" shows "fake-agy conversation: resume"

    When the fake agy of session "agy resumes" is told {"command":"prompt","text":"second","hold":true}
    Then the state database session "agy resumes" has hook status "running" with reason ""
    And the private tmux pane for session "agy resumes" shows "fake-agy hook fired: PreInvocation"
    And session "agy resumes" still holds its remembered conversation id
    When the fake agy of session "agy resumes" is told {"command":"stop"}
    Then the state database session "agy resumes" has hook status "idle" with reason ""
    When deck client "A" exits cleanly

  # R498: no agy hook says that it is waiting, so the dialog is read from the
  # pane. stale_after is an hour: no ordinary probe happens in these scenarios.
  Scenario: The folder-trust dialog, which comes before any hook, turns the row waiting
    Given the deck config probes agent panes only after an hour
    And a long-running fake "agy" binary that asks to trust the folder is on PATH for future deck clients
    And deck client "A" is started reconciling every two seconds
    When deck client "A" creates agy session "agy trust" with permission profile "safe"
    Then the private tmux pane for session "agy trust" shows "Do you trust the contents of this project?"
    And within two reconcile passes the state database session "agy trust" has probe status "waiting" with reason "folder trust"

    When the fake agy of session "agy trust" is told {"command":"trust"}
    Then the private tmux pane for session "agy trust" shows "fake-agy folder trusted"
    When the fake agy of session "agy trust" is told {"command":"prompt","text":"first","hold":true}
    Then the state database session "agy trust" has hook status "running" with reason ""
    When deck client "A" exits cleanly

  Scenario: A permission dialog turns a fresh hook's running row waiting, and the approval turns it running
    Given the deck config probes agent panes only after an hour
    And a long-running fake "agy" binary drawing its screen is on PATH for future deck clients
    And deck client "A" is started reconciling every two seconds
    When deck client "A" creates agy session "agy asks" with permission profile "safe"
    Then the private tmux pane for session "agy asks" shows "? for shortcuts"
    When the fake agy of session "agy asks" is told {"command":"prompt","text":"first","hold":true}
    Then the state database session "agy asks" has hook status "running" with reason ""

    When the fake agy of session "agy asks" is told {"command":"dialog","kind":"permission"}
    Then the private tmux pane for session "agy asks" shows "Requesting permission for:"
    And within two reconcile passes the state database session "agy asks" has probe status "waiting" with reason "permission prompt"

    When the fake agy of session "agy asks" is told {"command":"approve"}
    Then the state database session "agy asks" has hook status "running" with reason "run_command"
    When the fake agy of session "agy asks" is told {"command":"stop"}
    Then the state database session "agy asks" has hook status "idle" with reason ""
    When deck client "A" exits cleanly
