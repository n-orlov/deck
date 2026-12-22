Feature: Qwen Code sessions are launched and relaunched on one conversation id
  Qwen Code saves a conversation with its first prompt: `--resume` of one that
  never received a prompt exits 1, and `--session-id` of a saved one exits 1.
  Deck therefore relaunches a qwen session with `--session-id <same id>` until
  its transcript exists, and with `--resume <id>` after (R488, SPEC §8.5). The
  fake qwen refuses the wrong flag as the real one does.

  Scenario: relaunch before and after the first prompt keeps the conversation id
    Given a long-running fake "qwen" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates qwen session "qwen one" with permission profile "safe"
    Then deck client "A" screen contains "qwen one"
    And the audit log has 1 launch record for session "qwen one"
    And the audit log's most recent launch argv for session "qwen one" contains "--session-id"
    And the audit log's most recent launch argv for session "qwen one" contains "--approval-mode"
    And the conversation id of session "qwen one" is remembered
    And the private tmux pane for session "qwen one" shows "fake-qwen session: startup"
    When deck client "A" presses R on session "qwen one"
    Then the audit log records session "qwen one" entering starting 2 times
    And the audit log's most recent launch argv for session "qwen one" contains "--session-id"
    And the audit log's most recent launch argv for session "qwen one" does not contain "--resume"
    And the audit log's most recent launch argv for session "qwen one" contains its remembered conversation id
    And the private tmux pane for session "qwen one" shows "fake-qwen session: startup"
    When the first prompt "hello qwen" is typed into the qwen pane of session "qwen one"
    Then the fake qwen transcript of session "qwen one" holds the prompt "hello qwen"
    When deck client "A" presses R on session "qwen one"
    Then the audit log records session "qwen one" entering starting 3 times
    And the audit log's most recent launch argv for session "qwen one" contains "--resume"
    And the audit log's most recent launch argv for session "qwen one" does not contain "--session-id"
    And the audit log's most recent launch argv for session "qwen one" contains its remembered conversation id
    And the private tmux pane for session "qwen one" shows "fake-qwen session: resume"
    And the state database session "qwen one" still has its remembered conversation id
    When deck client "A" exits cleanly
