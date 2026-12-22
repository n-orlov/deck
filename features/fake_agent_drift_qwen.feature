Feature: Fake Qwen drift alarm
  The fake Qwen's panes and hook payloads must keep matching the real captures
  of Qwen Code in docs/spikes/captures/qwen/. These scenarios need no real
  Qwen, so they run in normal CI.

  Scenario: fake Qwen panes carry the key strings of the captures
    Given the fake Qwen fixture is built
    Then the fake Qwen pane matches the "idle" capture
    And the fake Qwen pane matches the "idle-plan" capture
    And the fake Qwen pane matches the "idle-edits" capture
    And the fake Qwen pane matches the "idle-yolo" capture
    And the fake Qwen pane matches the "running" capture
    And the fake Qwen pane matches the "waiting-permission" capture
    And the fake Qwen pane matches the "waiting-question" capture
    And the fake Qwen pane matches the "error" capture
    And the fake Qwen pane matches the "cancelled" capture
    And the fake Qwen refuses an unsaved conversation in the words of the "resume-missing" capture

  Scenario: fake Qwen hook payloads carry the keys of the captured payloads
    Given the fake Qwen fixture is built
    When the fake Qwen plays every hook event it sends
    Then every fake Qwen payload carries exactly the captured keys of its event
