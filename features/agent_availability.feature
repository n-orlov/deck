@create-session
Feature: Nothing installed means the Agent field offers only shell (requirement 114)
  A deck client started with no coding-agent binary on PATH still has a
  usable create modal: the Agent field's cycle is exactly {shell}, cycling
  never advances off it, and the help text says which registered kinds are
  hidden and why.

  @requirement-114-nothing-installed
  Scenario: with nothing installed the Agent field offers only shell
    Given deck client "A" is started
    When deck client "A" opens the create modal
    Then deck client "A" screen contains "Agent: shell (left/right cycles: shell)"
    # The missing-kind list is wider than one help line of framedDialog, so it
    # is checked as the two lines it wraps into.
    And deck client "A" screen contains, allowing word-wrap, "not on PATH: agy, claude,"
    And deck client "A" screen contains "codex, copilot, pi, qwen"
    When deck client "A" presses down 2 times in the open dialog
    And deck client "A" cycles the open dialog's field right
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: shell (left/right cycles: shell)"
    When deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-114-installed-between-opens
  Scenario: installing an agent after a client starts does not change that client, but a new client sees it
    # A deck client's environment is fixed at process start: it probes PATH
    # once and never again, so the only way to observe "claude just became
    # available" is to start a second client after the fake is installed --
    # client "A" (already running) must keep offering only shell.
    Given deck client "A" is started
    When deck client "A" opens the create modal
    Then deck client "A" screen contains "Agent: shell (left/right cycles: shell)"
    When deck client "A" closes the create modal
    And a fake "claude" binary is on PATH for future deck clients
    And deck client "B" is started
    When deck client "B" opens the create modal
    Then deck client "B" screen contains "Agent: shell (left/right cycles: claude, shell)"
    When deck client "B" closes the create modal
    And deck client "A" exits cleanly
    And deck client "B" exits cleanly

  @requirement-114-only-claude-installed
  Scenario: with only claude installed the Agent field offers shell and claude but not codex, copilot or pi
    Given a fake "claude" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" opens the create modal
    Then deck client "A" screen contains "Agent: shell (left/right cycles: claude, shell)"
    And deck client "A" screen contains, allowing word-wrap, "not on PATH: agy, codex,"
    And deck client "A" screen contains "copilot, pi, qwen"
    When deck client "A" presses down 2 times in the open dialog
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: claude (left/right cycles: claude, shell)"
    When deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: shell (left/right cycles: claude, shell)"
    When deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-114-only-codex-installed
  Scenario: with only codex installed the Agent field offers shell and codex but not claude or pi
    # R114's mechanism (the availability seam probed once at client start,
    # task 005/006) applied to codex exactly like the claude scenario
    # above -- codex resolving on the launch PATH is the only thing that
    # puts it in the cycle; nothing in internal/tui names "codex" itself
    # (that would violate the "no internal/tui edit required to add an
    # agent kind" prohibition).
    Given a fake "codex" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" opens the create modal
    Then deck client "A" screen contains "Agent: shell (left/right cycles: codex, shell)"
    And deck client "A" screen contains, allowing word-wrap, "not on PATH: agy, claude,"
    And deck client "A" screen contains "copilot, pi, qwen"
    When deck client "A" presses down 2 times in the open dialog
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: codex (left/right cycles: codex, shell)"
    When deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: shell (left/right cycles: codex, shell)"
    When deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-220-only-copilot-installed
  Scenario: with only copilot installed the Agent field offers shell and copilot but not claude, codex or pi
    Given a long-running fake "copilot" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" opens the create modal
    Then deck client "A" screen contains "Agent: shell (left/right cycles: copilot, shell)"
    And deck client "A" screen contains, allowing word-wrap, "not on PATH: agy, claude,"
    And deck client "A" screen contains "codex, pi, qwen"
    When deck client "A" presses down 2 times in the open dialog
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: copilot (left/right cycles: copilot, shell)"
    When deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: shell (left/right cycles: copilot, shell)"
    When deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-220-copilot-missing-like-codex
  Scenario: a host with no copilot on PATH reports it unavailable the way a missing codex is, and offers no launch that cannot start
    # codex and copilot are both absent here: the help line names them in the
    # same "not on PATH" sentence, and the Agent cycle never reaches either.
    Given a fake "claude" binary is on PATH for future deck clients
    And a fake "pi" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" opens the create modal
    Then deck client "A" screen contains "Agent: shell (left/right cycles: claude, pi, shell)"
    And deck client "A" screen contains, allowing word-wrap, "not on PATH: agy, codex,"
    And deck client "A" screen contains "copilot, qwen"
    When deck client "A" presses down 2 times in the open dialog
    And deck client "A" cycles the open dialog's field right
    And deck client "A" cycles the open dialog's field right
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: shell (left/right cycles: claude, pi, shell)"
    And deck client "A" screen does not contain "Agent: copilot"
    And deck client "A" screen does not contain "Agent: codex"
    When deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-114-create-preflight-refusal
  Scenario: an agent removed from PATH after the create modal opens is refused at submit, in-dialog, with nothing persisted
    # The Agent field's cycle list is only ever probed once, at client
    # start (task 005's availability seam) -- so it can still list claude
    # as available even after the fake binary that made it available has
    # since been removed from PATH. Submitting the create is the moment
    # deck's own create-preflight (internal/service.CreateAgent, task 010)
    # re-checks PATH for real: it must refuse in-dialog, leaving the modal
    # open with the typed name intact, rather than creating a doomed row.
    Given a fake "claude" binary is on PATH for future deck clients
    And deck client "A" is started
    # The rejection and the Agent and Name rows must all be in view at once;
    # with R233a's two event-hook fields the modal needs more than 30 rows.
    And deck client "A" terminal is resized to 100x44
    When deck client "A" opens the create modal
    And deck client "A" types "preflight-race" into the create modal name field
    And deck client "A" presses down 2 times in the open dialog
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: claude"
    When the fake "claude" binary is removed from PATH
    And deck client "A" submits the create modal expecting rejection
    Then deck client "A" screen contains "not found on PATH"
    And deck client "A" screen contains "Agent: claude"
    And deck client "A" screen contains "preflight-race"
    And the state database does not contain session "preflight-race"
    When deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-499-only-qwen-installed
  Scenario: with only qwen installed the Agent field offers shell and qwen, and names the others as missing
    Given a long-running fake "qwen" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" opens the create modal
    Then deck client "A" screen contains "Agent: shell (left/right cycles: qwen, shell)"
    And deck client "A" screen contains, allowing word-wrap, "not on PATH: agy, claude,"
    And deck client "A" screen contains "codex, copilot, pi"
    When deck client "A" presses down 2 times in the open dialog
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: qwen (left/right cycles: qwen, shell)"
    When deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: shell (left/right cycles: qwen, shell)"
    When deck client "A" closes the create modal
    And deck client "A" creates qwen session "made-qwen" with permission profile "safe"
    Then deck client "A" screen contains "made-qwen"
    And the audit log has 1 launch record for session "made-qwen"
    When deck client "A" exits cleanly

  @requirement-499-qwen-removed-before-submit
  Scenario: qwen removed from PATH after the create modal opens is refused at submit, with nothing persisted
    Given a long-running fake "qwen" binary is on PATH for future deck clients
    And deck client "A" is started
    And deck client "A" terminal is resized to 100x44
    When deck client "A" opens the create modal
    And deck client "A" types "gone-qwen" into the create modal name field
    And deck client "A" presses down 2 times in the open dialog
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: qwen"
    When the fake "qwen" binary is removed from PATH
    And deck client "A" submits the create modal expecting rejection
    Then deck client "A" screen contains "not found on PATH"
    And the state database does not contain session "gone-qwen"
    When deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-499-only-agy-installed
  Scenario: with only agy installed the Agent field offers shell and agy, and names the others as missing
    Given a long-running fake "agy" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" opens the create modal
    Then deck client "A" screen contains "Agent: shell (left/right cycles: agy, shell)"
    And deck client "A" screen contains, allowing word-wrap, "not on PATH: claude,"
    And deck client "A" screen contains "codex, copilot, pi, qwen"
    When deck client "A" presses down 2 times in the open dialog
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: agy (left/right cycles: agy, shell)"
    When deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: shell (left/right cycles: agy, shell)"
    When deck client "A" closes the create modal
    And deck client "A" creates agy session "made-agy" with permission profile "safe"
    Then deck client "A" screen contains "made-agy"
    And the audit log has 1 launch record for session "made-agy"
    When deck client "A" exits cleanly

  @requirement-499-agy-removed-before-submit
  Scenario: agy removed from PATH after the create modal opens is refused at submit, with nothing persisted
    Given a long-running fake "agy" binary is on PATH for future deck clients
    And deck client "A" is started
    And deck client "A" terminal is resized to 100x44
    When deck client "A" opens the create modal
    And deck client "A" types "gone-agy" into the create modal name field
    And deck client "A" presses down 2 times in the open dialog
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Agent: agy"
    When the fake "agy" binary is removed from PATH
    And deck client "A" submits the create modal expecting rejection
    Then deck client "A" screen contains "not found on PATH"
    And the state database does not contain session "gone-agy"
    When deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-114-remembered-agent-falls-back
  Scenario: an agent remembered from a previous create falls back to shell, unlabelled, once it is no longer installed
    # Task 024's persisted "last create agent" (SPEC.md:1364-1367) is read
    # once per client at store-open time and never re-checked against
    # PATH until the NEXT client opens the create modal (pickCreateAgent):
    # client "A" creates a pi session while the pi fake is installed,
    # persisting pi as the remembered agent to the shared state.db, then
    # the fake is removed from PATH before client "B" starts. "B" must
    # still open on shell, exactly like nothing had ever been remembered,
    # because pickCreateAgent degrades identically whether lastCreateAgent
    # is empty or merely no longer available -- and the help text must
    # carry no "(last used)" prefix, which createAgentHelp only ever adds
    # when pickCreateAgent's second return says the remembered value was
    # actually used.
    Given a fake "pi" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates pi session "piremembered" with permission profile "safe"
    And deck client "A" exits cleanly
    And the fake "pi" binary is removed from PATH
    And deck client "B" is started
    When deck client "B" opens the create modal
    Then deck client "B" screen contains "Agent: shell (left/right cycles: shell)"
    And deck client "B" screen contains, allowing word-wrap, "not on PATH: agy, claude,"
    And deck client "B" screen contains "codex, copilot, pi, qwen"
    # Disambiguated exactly like settings.feature's clear-recent-cwds
    # scenario: "(last used) " prefixes whichever field's help currently
    # carries a remembered value, so this must pin the Agent field's own
    # full help text, not the bare shared prefix, or a stale cwd prefill
    # from this same session's create would satisfy it vacuously.
    And deck client "B" screen does not contain "(last used) which coding agent adapter launches this session"
    When deck client "B" closes the create modal
    And deck client "B" exits cleanly
