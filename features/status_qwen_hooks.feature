@status-qwen-hooks
Feature: Qwen Code hook status truth
  fake-qwen runs, inside its real pane, the hooks of the settings file deck
  wrote and named in QWEN_CODE_SYSTEM_DEFAULTS_PATH (R490, R491, SPEC §8.5).

  Scenario: A full turn goes idle, running and idle, and stores no prompt
    Given a long-running fake "qwen" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates qwen session "qwen turn" with permission profile "safe"
    Then the state database session "qwen turn" has hook status "idle" with reason "startup"

    When the fake qwen of session "qwen turn" is told {"command":"prompt","text":"unique-qwen-message-4d1e","hold":true}
    Then the state database session "qwen turn" has hook status "running" with reason ""
    And within one configured reconcile interval deck client "A" screen contains "running"

    When the fake qwen of session "qwen turn" is told {"command":"stop"}
    Then the state database session "qwen turn" has hook status "idle" with reason ""
    And session "qwen turn" has a "stop" event
    And session "qwen turn" has a "user_prompt_submitted" event
    And no stored event and no deck log holds the prompt "unique-qwen-message-4d1e"
    When deck client "A" exits cleanly

  Scenario: A permission dialog waits, and its approval runs again
    Given a long-running fake "qwen" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates qwen session "qwen asks" with permission profile "safe"
    Then the state database session "qwen asks" has hook status "idle" with reason "startup"

    When the fake qwen of session "qwen asks" is told {"command":"prompt","text":"make a file","hold":true}
    Then the state database session "qwen asks" has hook status "running" with reason ""
    When the fake qwen of session "qwen asks" is told {"command":"dialog","kind":"permission","text":"touch zz.txt"}
    Then the state database session "qwen asks" has hook status "waiting" with reason "permission_prompt"
    And within one configured reconcile interval deck client "A" screen contains "waiting"

    When the fake qwen of session "qwen asks" is told {"command":"approve"}
    Then the state database session "qwen asks" has hook status "running" with reason "run_shell_command"
    When the fake qwen of session "qwen asks" is told {"command":"stop"}
    Then the state database session "qwen asks" has hook status "idle" with reason ""
    When deck client "A" exits cleanly

  Scenario: The row follows the new session id after /clear
    Given a long-running fake "qwen" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates qwen session "qwen clears" with permission profile "safe"
    Then the state database session "qwen clears" has hook status "idle" with reason "startup"
    And the conversation id of session "qwen clears" is remembered

    When the first prompt "/clear" is typed into the qwen pane of session "qwen clears"
    Then the state database session "qwen clears" has hook status "idle" with reason "clear"
    And session "qwen clears" has moved on to another conversation id
    And session "qwen clears" has a "session_end" event
    When the fake qwen of session "qwen clears" is told {"command":"prompt","text":"again","hold":true}
    Then the state database session "qwen clears" has hook status "running" with reason ""

    When the first prompt "/quit" is typed into the qwen pane of session "qwen clears"
    Then the state database session "qwen clears" has hook status "stopped" with reason "prompt_input_exit"
    When deck client "A" exits cleanly

  Scenario: A turn and a dialog cancelled with Esc return to idle from the pane probe
    # Qwen Code fires no Stop for a turn or dialog cancelled with Esc (R491), so
    # only the pane can end the hook's running or waiting verdict (R492).
    Given the deck config probes agent panes quickly
    And a long-running fake "qwen" binary rendering its screen is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates qwen session "qwen escapes" with permission profile "safe"
    And the fake qwen of session "qwen escapes" is told {"command":"prompt","text":"a very long job","hold":true}
    Then the state database session "qwen escapes" has probe status "running" with reason "working indicator"
    And session "qwen escapes" has a "user_prompt_submitted" event

    When the fake qwen of session "qwen escapes" is told {"command":"esc"}
    Then the state database session "qwen escapes" has probe status "idle" with reason "composer ready"
    And session "qwen escapes" has no "stop" event
    And within 3 seconds deck client "A" row "qwen escapes" contains "sampled"

    When the fake qwen of session "qwen escapes" is told {"command":"prompt","text":"make a file","hold":true}
    And the fake qwen of session "qwen escapes" is told {"command":"dialog","kind":"permission","text":"touch zz.txt"}
    # The fake draws the dialog before it runs the dialog's hooks and reads no
    # input until they return, so Esc waits for the last of them (#219).
    Then the state database session "qwen escapes" has an event of kind "notification" with reason containing "permission_prompt"
    And the state database session "qwen escapes" has probe status "waiting" with reason "confirmation dialog"
    When the fake qwen of session "qwen escapes" is told {"command":"esc"}
    Then the state database session "qwen escapes" has probe status "idle" with reason "composer ready"
    And session "qwen escapes" has no "stop" event
    When deck client "A" exits cleanly
