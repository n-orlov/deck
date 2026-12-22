@requirement-22-undo-toast
Feature: Undo toast after x, and the dd delete/tombstone chord
  x still kills with no confirmation and still refuses an already-stopped
  row, but a successful kill leaves a toast naming undo, actionable for
  exactly DECK_UNDO_MS, that u resumes -- once the window is gone (expired,
  or already spent by an earlier u), u does nothing. Task 106 adds dd's
  own grace-window/reap scenarios to this same file.

  Scenario: x kills without confirmation and refuses to kill an already-stopped row
    Given deck client "A" is started
    And deck client "A" creates shell session "undo-basics"
    Then the private tmux session "deck_undo-basics" exists
    When deck client "A" kills its selected session
    Then the private tmux session "deck_undo-basics" does not exist
    And the state database session "undo-basics" is "stopped" from "user" with killed_by_user=1
    When deck client "A" kills its selected session
    Then deck client "A" screen contains "already stopped"
    When deck client "A" exits cleanly

  Scenario: u undoes the most recent kill inside its DECK_UNDO_MS window
    Given deck client "A" is started
    And deck client "A" creates shell session "undo-resumes"
    When deck client "A" kills its selected session
    Then deck client "A" screen contains "press u to undo"
    When deck client "A" presses u
    Then deck client "A" screen contains "running"
    And the private tmux session "deck_undo-resumes" exists
    And the state database contains session "undo-resumes" with status "running"
    When deck client "A" exits cleanly

  Scenario: u does nothing once the undo window has expired
    Given deck client "A" is started with a short undo window
    And deck client "A" creates shell session "undo-expires"
    When deck client "A" kills its selected session
    And 400 milliseconds pass
    Then deck client "A" screen does not contain "press u to undo"
    When deck client "A" presses u
    Then the private tmux session "deck_undo-expires" does not exist
    And the state database session "undo-expires" is "stopped" from "user" with killed_by_user=1
    When deck client "A" exits cleanly

  Scenario: a single d shows a pending-delete indicator and changes nothing in the store
    Given deck client "A" is started
    And deck client "A" creates shell session "dd-pending"
    When deck client "A" presses d
    Then deck client "A" screen contains "press d again to confirm"
    And the state database session "dd-pending" is not tombstoned
    And the private tmux session "deck_dd-pending" exists
    When deck client "A" clears the pending delete indicator with escape
    Then deck client "A" screen does not contain "press d again to confirm"
    And the state database session "dd-pending" is not tombstoned
    When deck client "A" exits cleanly

  Scenario: d followed by any other key performs no destructive action
    Given deck client "A" is started
    And deck client "A" creates shell session "dd-interrupted"
    When deck client "A" presses d
    And deck client "A" clears the pending delete indicator by pressing "j"
    Then deck client "A" screen does not contain "press d again to confirm"
    And the state database session "dd-interrupted" is not tombstoned
    And the private tmux session "deck_dd-interrupted" exists
    When deck client "A" exits cleanly

  Scenario: the second d opens a confirm dialog naming what survives, esc cancels leaving the row untombstoned
    Given deck client "A" is started
    And deck client "A" creates shell session "dd-confirm-cancel"
    When deck client "A" presses dd
    Then deck client "A" screen contains "Conversation:"
    And deck client "A" screen contains "Working directory:"
    When deck client "A" closes the dialog with escape
    Then the state database session "dd-confirm-cancel" is not tombstoned
    And the private tmux session "deck_dd-confirm-cancel" exists
    When deck client "A" exits cleanly

  Scenario: submitting the confirm dialog kills the live pane, tombstones the row, and it disappears from the sidebar immediately
    Given deck client "A" is started
    And deck client "A" creates shell session "dd-submit"
    When deck client "A" presses dd
    And deck client "A" submits the open dialog
    Then deck client "A" screen does not contain "dd-submit"
    And the private tmux session "deck_dd-submit" does not exist
    And the state database session "dd-submit" is tombstoned
    When deck client "A" exits cleanly

  Scenario: the dd confirm dialog obeys the §11.4 contract -- the mouse can neither cancel nor confirm it, at its border, its body or outside it
    Given deck client "A" is started
    And deck client "A" creates shell session "dd-mouse"
    # Settle by name before the confirm dialog opens (task cure-01-02,
    # R150): the dialog hides the row, but a still-"starting" shell
    # promoting to "running" in the background (SPEC SS7) after the
    # baseline below is captured is still a change the reconcile loop
    # could make between the capture and the later byte-exact compare.
    And within one configured reconcile interval deck client "A" row "dd-mouse" contains "running"
    When deck client "A" presses dd
    Then deck client "A" screen contains "Conversation:"
    When deck client "A" captures its frame as "before-dd-mouse"
    And deck client "A" clicks at column 1 row 1
    And deck client "A" clicks at column 40 row 5
    And deck client "A" clicks at column 95 row 25
    Then deck client "A" frame still matches the captured "before-dd-mouse" frame
    And the state database session "dd-mouse" is not tombstoned
    When deck client "A" closes the dialog with escape
    And deck client "A" exits cleanly

  Scenario: the dd confirm dialog width is 80% of the viewport clamped to [26,80], at both clamp ends
    Given deck client "A" is started with terminal size 30x60
    And deck client "A" creates shell session "dd-width-lower"
    When deck client "A" presses dd
    Then deck client "A" dialog box width is 26
    When deck client "A" closes the dialog with escape
    And deck client "A" exits cleanly

  Scenario: the dd confirm dialog width saturates at 80 well past the upper clamp
    Given deck client "A" is started with terminal size 220x30
    And deck client "A" creates shell session "dd-width-upper"
    When deck client "A" presses dd
    Then deck client "A" dialog box width is 80
    When deck client "A" closes the dialog with escape
    And deck client "A" exits cleanly

  @requirement-23-delete-undo
  Scenario: u restores a deleted row inside its DECK_DELETE_GRACE_MS window
    Given deck client "A" is started with a short delete grace window
    And deck client "A" creates shell session "dd-undo-restores"
    When deck client "A" presses dd
    And deck client "A" submits the open dialog
    Then deck client "A" screen contains "press u to undo"
    And the state database session "dd-undo-restores" is tombstoned
    When deck client "A" presses u
    Then deck client "A" screen contains "dd-undo-restores"
    And the state database session "dd-undo-restores" is not tombstoned
    When deck client "A" exits cleanly

  @requirement-23-delete-reap
  Scenario: u does nothing once the delete grace window has expired, and the row is reaped
    Given deck client "A" is started with a short delete grace window
    And deck client "A" creates shell session "dd-reap-expires"
    When deck client "A" presses dd
    And deck client "A" submits the open dialog
    And 400 milliseconds pass
    Then deck client "A" screen does not contain "press u to undo"
    And the state database session "dd-reap-expires" is reaped
    When deck client "A" presses u
    Then the state database session "dd-reap-expires" is reaped
    When deck client "A" exits cleanly

  @requirement-24-reap-leaves-no-trace
  Scenario: reaping a deleted session removes its store rows and deck's own per-session files, but never the audit log's earlier history
    Given deck client "A" is started with a short delete grace window
    And deck client "A" creates shell session "dd-reap-no-trace"
    And deck client "A" seeds captures and a history file for session "dd-reap-no-trace"
    When deck client "A" presses dd
    And deck client "A" submits the open dialog
    And 400 milliseconds pass
    Then the state database session "dd-reap-no-trace" is reaped
    And the captures directory and history file for reaped session "dd-reap-no-trace" are gone
    And the audit log still contains an earlier event for reaped session "dd-reap-no-trace"
    When deck client "A" exits cleanly

  @requirement-29-kill
  Scenario: killing a session leaves its adversarially-seeded cwd fingerprint unchanged
    Given deck client "A" is started
    And a scratch directory "fp-kill" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates shell session "fp-kill-session" with cwd the scratch directory labelled "fp-kill"
    And the directory "fp-kill" is fingerprinted as "before-kill"
    When deck client "A" kills its selected session
    Then the directory "fp-kill" still matches fingerprint "before-kill"
    When deck client "A" exits cleanly

  @requirement-29-kill-undo
  Scenario: undoing a kill leaves its adversarially-seeded cwd fingerprint unchanged
    Given deck client "A" is started
    And a scratch directory "fp-kill-undo" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates shell session "fp-kill-undo-session" with cwd the scratch directory labelled "fp-kill-undo"
    And the directory "fp-kill-undo" is fingerprinted as "before-kill-undo"
    When deck client "A" kills its selected session
    And deck client "A" presses u
    Then deck client "A" screen contains "running"
    And the directory "fp-kill-undo" still matches fingerprint "before-kill-undo"
    When deck client "A" exits cleanly

  @requirement-29-delete
  Scenario: dd (delete) leaves its adversarially-seeded cwd fingerprint unchanged
    Given deck client "A" is started
    And a scratch directory "fp-delete" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates shell session "fp-delete-session" with cwd the scratch directory labelled "fp-delete"
    And the directory "fp-delete" is fingerprinted as "before-delete"
    When deck client "A" presses dd
    And deck client "A" submits the open dialog
    Then the state database session "fp-delete-session" is tombstoned
    And the directory "fp-delete" still matches fingerprint "before-delete"
    When deck client "A" exits cleanly

  @requirement-29-delete-undo
  Scenario: undoing a delete leaves its adversarially-seeded cwd fingerprint unchanged
    Given deck client "A" is started with a short delete grace window
    And a scratch directory "fp-delete-undo" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates shell session "fp-delete-undo-session" with cwd the scratch directory labelled "fp-delete-undo"
    And the directory "fp-delete-undo" is fingerprinted as "before-delete-undo"
    When deck client "A" presses dd
    And deck client "A" submits the open dialog
    Then deck client "A" screen contains "press u to undo"
    When deck client "A" presses u
    Then deck client "A" screen contains "fp-delete-undo-session"
    And the state database session "fp-delete-undo-session" is not tombstoned
    And the directory "fp-delete-undo" still matches fingerprint "before-delete-undo"
    When deck client "A" exits cleanly

  @requirement-29-reap
  Scenario: reaping a deleted session leaves its adversarially-seeded cwd fingerprint unchanged
    Given deck client "A" is started with a short delete grace window
    And a scratch directory "fp-reap" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates shell session "fp-reap-session" with cwd the scratch directory labelled "fp-reap"
    And the directory "fp-reap" is fingerprinted as "before-reap"
    When deck client "A" presses dd
    And deck client "A" submits the open dialog
    And 400 milliseconds pass
    Then the state database session "fp-reap-session" is reaped
    And the directory "fp-reap" still matches fingerprint "before-reap"
    When deck client "A" exits cleanly

  @requirement-29-purge
  Scenario: choosing purge in the delete confirm leaves its adversarially-seeded cwd fingerprint unchanged
    Given a fake "claude" binary is on PATH for future deck clients
    And deck client "A" is started
    And a scratch directory "fp-purge" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates claude session "fp-purge-session" with permission profile "safe" and message "hello from fp-purge" with cwd the scratch directory labelled "fp-purge"
    Then deck client "A" screen contains "resumable"
    And the directory "fp-purge" is fingerprinted as "before-purge"
    When deck client "A" presses dd
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Will delete:"
    When deck client "A" submits the open dialog
    Then the state database session "fp-purge-session" is tombstoned
    And the directory "fp-purge" still matches fingerprint "before-purge"
    When deck client "A" exits cleanly

  @requirement-29-archive
  Scenario: archiving an already-stopped session leaves its adversarially-seeded cwd fingerprint unchanged
    Given deck client "A" is started with a short undo window
    And a scratch directory "fp-archive" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates shell session "fp-archive-session" with cwd the scratch directory labelled "fp-archive"
    And the directory "fp-archive" is fingerprinted as "before-archive"
    When deck client "A" kills its selected session
    Then the state database contains session "fp-archive-session" with status "stopped"
    When 300 milliseconds pass
    And deck client "A" archives its selected session "fp-archive-session"
    Then the state database session "fp-archive-session" is archived
    And the directory "fp-archive" still matches fingerprint "before-archive"
    When deck client "A" exits cleanly

  @requirement-29-kill-and-archive
  Scenario: A on a non-stopped session (kill-and-archive as one action) leaves its adversarially-seeded cwd fingerprint unchanged
    Given deck client "A" is started
    And a scratch directory "fp-kill-and-archive" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates shell session "fp-kill-and-archive-session" with cwd the scratch directory labelled "fp-kill-and-archive"
    And the directory "fp-kill-and-archive" is fingerprinted as "before-kill-and-archive"
    When deck client "A" archives its selected session "fp-kill-and-archive-session"
    Then the private tmux session "deck_fp-kill-and-archive-session" does not exist
    And the state database session "fp-kill-and-archive-session" is archived
    And the directory "fp-kill-and-archive" still matches fingerprint "before-kill-and-archive"
    When deck client "A" exits cleanly

  @requirement-29-bulk-kill
  Scenario: bulk x on a marked set leaves both adversarially-seeded cwd fingerprints unchanged
    Given deck client "A" is started with a short undo window
    And a scratch directory "fp-bk-1/cwd" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And a scratch directory "fp-bk-2/cwd" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates shell session "bk-one" with cwd the scratch directory labelled "fp-bk-1/cwd"
    And deck client "A" creates shell session "bk-two" with cwd the scratch directory labelled "fp-bk-2/cwd"
    And the directory "fp-bk-1/cwd" is fingerprinted as "before-bk-one"
    And the directory "fp-bk-2/cwd" is fingerprinted as "before-bk-two"
    When deck client "A" sends "k"
    And 100 milliseconds pass
    And deck client "A" sends "m"
    Then deck client "A" screen contains "bk-one running"
    And deck client "A" row "bk-one" is marked
    When deck client "A" sends "j"
    Then deck client "A" screen contains "> ~ bk-two running"
    When deck client "A" sends "m"
    Then deck client "A" screen contains "bk-one running"
    And deck client "A" row "bk-one" is marked
    And deck client "A" screen contains "bk-two running"
    And deck client "A" row "bk-two" is marked
    When deck client "A" sends "x"
    Then the state database contains session "bk-one" with status "stopped"
    And the state database contains session "bk-two" with status "stopped"
    And the directory "fp-bk-1/cwd" still matches fingerprint "before-bk-one"
    And the directory "fp-bk-2/cwd" still matches fingerprint "before-bk-two"
    When deck client "A" exits cleanly

  @requirement-29-bulk-delete
  Scenario: dd on a marked set leaves both adversarially-seeded cwd fingerprints unchanged
    Given deck client "A" is started
    And 200 milliseconds pass
    And a scratch directory "fp-bd-1/cwd" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And a scratch directory "fp-bd-2/cwd" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates shell session "bd-one" with cwd the scratch directory labelled "fp-bd-1/cwd"
    And deck client "A" creates shell session "bd-two" with cwd the scratch directory labelled "fp-bd-2/cwd"
    And the directory "fp-bd-1/cwd" is fingerprinted as "before-bd-one"
    And the directory "fp-bd-2/cwd" is fingerprinted as "before-bd-two"
    When deck client "A" sends "k"
    And 100 milliseconds pass
    And deck client "A" sends "m"
    Then deck client "A" screen contains "bd-one running"
    And deck client "A" row "bd-one" is marked
    When deck client "A" sends "j"
    Then deck client "A" screen contains "> ~ bd-two running"
    When deck client "A" sends "m"
    Then deck client "A" screen contains "bd-one running"
    And deck client "A" row "bd-one" is marked
    And deck client "A" screen contains "bd-two running"
    And deck client "A" row "bd-two" is marked
    When deck client "A" presses dd
    Then deck client "A" screen contains "Delete 2 marked sessions"
    When deck client "A" submits the open dialog
    Then the state database session "bd-one" is tombstoned
    And the state database session "bd-two" is tombstoned
    And the directory "fp-bd-1/cwd" still matches fingerprint "before-bd-one"
    And the directory "fp-bd-2/cwd" still matches fingerprint "before-bd-two"
    When deck client "A" exits cleanly

  @requirement-29-batch-undo
  Scenario: undoing a bulk kill leaves both adversarially-seeded cwd fingerprints unchanged
    Given deck client "A" is started with a short undo window
    And a scratch directory "fp-bu-1/cwd" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And a scratch directory "fp-bu-2/cwd" is seeded with:
      | path         | kind | content             | mode |
      | state.db     | file | fake-database-bytes |      |
      | .hidden      | file | dotfile-content      |      |
      | subdir       | dir  |                      |      |
      | readonly.txt | file | cannot-write-me      | 0444 |
    And deck client "A" creates shell session "bu-one" with cwd the scratch directory labelled "fp-bu-1/cwd"
    And deck client "A" creates shell session "bu-two" with cwd the scratch directory labelled "fp-bu-2/cwd"
    And the directory "fp-bu-1/cwd" is fingerprinted as "before-bu-one"
    And the directory "fp-bu-2/cwd" is fingerprinted as "before-bu-two"
    When deck client "A" sends "k"
    And 100 milliseconds pass
    And deck client "A" sends "m"
    Then deck client "A" screen contains "bu-one running"
    And deck client "A" row "bu-one" is marked
    When deck client "A" sends "j"
    Then deck client "A" screen contains "> ~ bu-two running"
    When deck client "A" sends "m"
    Then deck client "A" screen contains "bu-one running"
    And deck client "A" row "bu-one" is marked
    And deck client "A" screen contains "bu-two running"
    And deck client "A" row "bu-two" is marked
    When deck client "A" sends "x"
    Then the state database contains session "bu-one" with status "stopped"
    And the state database contains session "bu-two" with status "stopped"
    When deck client "A" presses u
    Then the state database contains session "bu-one" with status "running"
    And the state database contains session "bu-two" with status "running"
    And the directory "fp-bu-1/cwd" still matches fingerprint "before-bu-one"
    And the directory "fp-bu-2/cwd" still matches fingerprint "before-bu-two"
    When deck client "A" exits cleanly

  @requirement-2-monotonic-windows
  Scenario: both the undo window and the delete grace window keep advancing while DECK_CLOCK is frozen
    Given deck client "A" is started with the clock frozen at "2025-01-02T03:04:05Z" and short undo and delete windows
    And deck client "A" creates shell session "frozen-monotonic"
    When deck client "A" kills its selected session
    Then deck client "A" screen contains "press u to undo"
    When deck client "A" presses dd
    And deck client "A" submits the open dialog
    Then the state database session "frozen-monotonic" is tombstoned
    When 400 milliseconds pass
    Then deck client "A" screen does not contain "press u to undo"
    And the state database session "frozen-monotonic" is reaped
    When deck client "A" presses u
    Then the state database session "frozen-monotonic" is reaped
    When deck client "A" exits cleanly

  @requirement-25-delete-without-purge
  Scenario: dd without purge leaves the agent's transcript intact through delete and reap
    Given a fake "claude" binary is on PATH for future deck clients
    And deck client "A" is started with a short delete grace window
    When deck client "A" creates claude session "purge-keep" with permission profile "safe" and message "hello from purge-keep"
    Then deck client "A" screen contains "resumable"
    And the fake claude transcript for session "purge-keep" is captured as "keep-before"
    When deck client "A" presses dd
    Then deck client "A" screen contains "Purge:"
    And deck client "A" screen contains "keep"
    When deck client "A" submits the open dialog
    And 400 milliseconds pass
    Then the state database session "purge-keep" is reaped
    And the transcript captured as "keep-before" still exists byte-identical
    When deck client "A" exits cleanly

  @requirement-26-purge-conversation
  Scenario: choosing purge in the delete confirm removes only the agent's declared transcript file
    Given a fake "claude" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates claude session "purge-remove" with permission profile "safe" and message "hello from purge-remove"
    Then deck client "A" screen contains "resumable"
    And the fake claude transcript for session "purge-remove" is captured as "purge-before"
    When deck client "A" presses dd
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Will delete:"
    When deck client "A" submits the open dialog
    Then the state database session "purge-remove" is tombstoned
    And the transcript captured as "purge-before" no longer exists
    When deck client "A" exits cleanly

  @requirement-25-delete-without-purge
  Scenario: dd without purge leaves the codex agent's transcript intact through delete and reap
    # R127: mirrors the claude scenario above for codex, whose transcript
    # convention (cmd/fake-codex's own rollout file, task 021) and
    # conversation id (minted only on first prompt, never at launch) both
    # differ from claude's -- proving dd's own kill/tombstone/reap path
    # never touches it either way is not implied by the claude coverage.
    Given a long-running fake "codex" binary is on PATH for future deck clients
    And deck client "A" is started with a short delete grace window
    When deck client "A" creates codex session "codex-purge-keep" with permission profile "safe"
    Then deck client "A" screen contains "codex-purge-keep"
    When fake Codex session "codex-purge-keep" is prompted with "hello from codex-purge-keep"
    Then within 3 seconds deck client "A" row "codex-purge-keep" contains "live"
    And the fake codex transcript for session "codex-purge-keep" is captured as "codex-keep-before"
    When deck client "A" presses dd
    Then deck client "A" screen contains "Purge:"
    And deck client "A" screen contains "keep"
    When deck client "A" submits the open dialog
    And 400 milliseconds pass
    Then the state database session "codex-purge-keep" is reaped
    And the transcript captured as "codex-keep-before" still exists byte-identical
    When deck client "A" exits cleanly

  @requirement-26-purge-conversation
  Scenario: choosing purge in the delete confirm removes only the codex agent's declared transcript file
    # R127: mirrors the claude scenario above for codex -- purge deletes
    # exactly codex's own declared TranscriptPaths file (task 015), never
    # anything keyed by claude's convention or a codex-specific one built
    # just for this dialog.
    Given a long-running fake "codex" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates codex session "codex-purge-remove" with permission profile "safe"
    Then deck client "A" screen contains "codex-purge-remove"
    When fake Codex session "codex-purge-remove" is prompted with "hello from codex-purge-remove"
    Then within 3 seconds deck client "A" row "codex-purge-remove" contains "live"
    And the fake codex transcript for session "codex-purge-remove" is captured as "codex-purge-before"
    When deck client "A" presses dd
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Will delete:"
    When deck client "A" submits the open dialog
    Then the state database session "codex-purge-remove" is tombstoned
    And the transcript captured as "codex-purge-before" no longer exists
    When deck client "A" exits cleanly

  @requirement-27-archive-stopped
  Scenario: A archives an already-stopped session, hidden from the default list with its status unchanged
    Given deck client "A" is started with a short undo window
    And deck client "A" creates shell session "archive-stopped"
    When deck client "A" kills its selected session
    Then the state database contains session "archive-stopped" with status "stopped"
    When 300 milliseconds pass
    And deck client "A" archives its selected session "archive-stopped"
    Then the state database session "archive-stopped" is archived
    And the state database contains session "archive-stopped" with status "stopped"
    When deck client "A" exits cleanly

  @requirement-27-archive-kill-and-archive
  Scenario: A on a non-stopped session offers kill and archive as one action instead of refusing
    Given deck client "A" is started
    And deck client "A" creates shell session "archive-running"
    When deck client "A" archives its selected session "archive-running"
    Then the private tmux session "deck_archive-running" does not exist
    And the state database session "archive-running" is archived
    And the state database contains session "archive-running" with status "stopped"
    When deck client "A" exits cleanly

  @requirement-27-archive-confirm-writes-nothing
  Scenario: A on a running session opens a confirm that names the kill and writes nothing until it is confirmed
    # R72 (issue #10, SPEC.md:752): the keypress that lost the operator a
    # working session. `A` is Shift+a and `a` is attach, so the press itself
    # must write NOTHING -- the agent stays alive and archived_at stays 0 --
    # and the dialog must say in as many words that confirming kills it.
    # A second `A` inside the dialog is not a keymap key: the confirm
    # suppresses the bare-letter keymap, so it changes nothing either.
    Given deck client "A" is started
    And deck client "A" creates shell session "archive-confirm-live"
    When deck client "A" presses A on its selected session "archive-confirm-live"
    Then deck client "A" screen contains "kills the live agent"
    And the private tmux session "deck_archive-confirm-live" exists
    And the state database session "archive-confirm-live" is not archived
    When deck client "A" presses "A" again inside the archive confirm for "archive-confirm-live"
    Then the private tmux session "deck_archive-confirm-live" exists
    And the state database session "archive-confirm-live" is not archived
    When deck client "A" closes the dialog with escape
    Then deck client "A" screen contains "archive-confirm-live"
    And the private tmux session "deck_archive-confirm-live" exists
    And the state database session "archive-confirm-live" is not archived
    When deck client "A" exits cleanly

  @requirement-27-archive-confirm-kills-and-archives
  Scenario: confirming the archive dialog lands both the kill and the archived flag
    # The other half of R72: the confirm is not a dead end -- Enter performs
    # exactly the kill-and-archive the dialog described, and the row leaves
    # the default list.
    Given deck client "A" is started
    And deck client "A" creates shell session "archive-confirm-submit"
    When deck client "A" presses A on its selected session "archive-confirm-submit"
    Then the state database session "archive-confirm-submit" is not archived
    When deck client "A" submits the open dialog
    Then the private tmux session "deck_archive-confirm-submit" does not exist
    And the state database session "archive-confirm-submit" is archived
    # The DB row is archived before the TUI renders the result, so this
    # polling positive assertion has to land BEFORE the negative one below,
    # which reads the current frame without waiting. The frame that raises
    # the toast is the one that already hides the row.
    And deck client "A" screen contains "Killed and archived"
    And deck client "A" screen does not contain "archive-confirm-submit"
    When deck client "A" exits cleanly

  @requirement-27-archive-undo-toast
  Scenario: a confirmed archive says what happened and u puts the row back in the default list
    # R72's second half (issue #10, SPEC.md:752 "On success a toast says what
    # happened, with `u` to undo"). The confirm stops an ACCIDENTAL archive;
    # this is the way back out of a deliberate one aimed at the wrong row,
    # without the operator having to know that the row is now only reachable
    # inside the `/` filter. The toast reports the kill too, because on a live
    # row that is what confirming did -- and it offers `u` to unarchive, which
    # is the only part that is reversible (the agent stays stopped).
    #
    # No filter is ever opened here: the row must come back to the DEFAULT
    # list, which is exactly what `A` took it out of.
    Given deck client "A" is started
    And deck client "A" creates shell session "archive-undo"
    When deck client "A" presses A on its selected session "archive-undo"
    And deck client "A" submits the open dialog
    Then the state database session "archive-undo" is archived
    And deck client "A" screen contains "Killed and archived"
    And deck client "A" screen contains "press u to unarchive"
    When deck client "A" undoes the archive with u for "archive-undo"
    Then the state database session "archive-undo" is not archived
    And deck client "A" screen contains "archive-undo stopped"
    And deck client "A" screen does not contain "press u to unarchive"
    And deck client "A" screen does not contain "Filter:"
    When deck client "A" exits cleanly

  @requirement-28-mark-bulk-actions
  Scenario: m marks a batch by session id and x kills every marked non-stopped session
    Given deck client "A" is started with a short undo window
    And deck client "A" creates shell session "batch-alpha"
    When deck client "A" kills its selected session
    Then the private tmux session "deck_batch-alpha" does not exist
    And 300 milliseconds pass
    And deck client "A" screen does not contain "press u to undo"
    And deck client "A" creates shell session "batch-beta"
    And deck client "A" creates shell session "batch-gamma"
    # R137/D.1 (task 012) made a group header a cursor stop, and R137/D.2
    # (task 013) makes every session-scoped key -- `m` among them -- inert
    # while the cursor rests on one (SPEC §11). The `k`, `k` walk this
    # scenario used to open with therefore overshot the top ROW onto the
    # `default` header, where the first `m` correctly did nothing, leaving
    # only one of the two rows marked. Selecting the row by name states the
    # intent (mark batch-beta, then its neighbour batch-gamma) instead of
    # counting keystrokes against a stop list that has since gained an
    # entry; `j` between the two marks stays a plain row-to-row move, both
    # rows being in the same group.
    And deck client "A" selects session "batch-beta"
    And 100 milliseconds pass
    And deck client "A" sends "m"
    And 100 milliseconds pass
    And deck client "A" sends "j"
    And 100 milliseconds pass
    And deck client "A" sends "m"
    Then deck client "A" screen contains "batch-beta running"
    And deck client "A" row "batch-beta" is marked
    And deck client "A" screen contains "batch-gamma running"
    And deck client "A" row "batch-gamma" is marked
    When deck client "A" sends "x"
    Then the state database contains session "batch-alpha" with status "stopped"
    And the state database contains session "batch-beta" with status "stopped"
    And the state database contains session "batch-gamma" with status "stopped"
    And the private tmux sessions "deck_batch-beta" and "deck_batch-gamma" do not exist
    And deck client "A" screen contains "Killed 2 sessions"
    And deck client "A" screen contains "batch-beta stopped"
    And deck client "A" screen contains "batch-gamma stopped"
    When deck client "A" exits cleanly

  @requirement-28-mark-bulk-actions
  Scenario: one u undoes a whole batch x killed
    Given deck client "A" is started with a short undo window
    And deck client "A" creates shell session "batch-alpha"
    When deck client "A" kills its selected session
    Then the private tmux session "deck_batch-alpha" does not exist
    And 300 milliseconds pass
    And deck client "A" screen does not contain "press u to undo"
    And deck client "A" creates shell session "batch-beta"
    And deck client "A" creates shell session "batch-gamma"
    # Rows are selected by name, not by counting keystrokes against the stop list.
    And deck client "A" selects session "batch-beta"
    And 100 milliseconds pass
    And deck client "A" sends "m"
    And 100 milliseconds pass
    And deck client "A" sends "j"
    And 100 milliseconds pass
    And deck client "A" sends "m"
    Then deck client "A" screen contains "batch-beta running"
    And deck client "A" row "batch-beta" is marked
    And deck client "A" screen contains "batch-gamma running"
    And deck client "A" row "batch-gamma" is marked
    When deck client "A" sends "x"
    # The u below is pressed inside the live undo window, so the only step
    # between the x and the u is the wait for the toast that says the batch
    # undo is armed: it names the same state `u` reads, and the bulk kill had
    # already finished (its rows are `stopped` in the state database, which the
    # scenario above asserts) before it set that state. Nothing else is observed
    # there: a database poll or a second frame wait spends window the batch
    # undo needs, and a loaded agent can spend all 200ms on them.
    Then deck client "A" screen contains "Killed 2 sessions"
    When deck client "A" presses u
    # The toast can paint one frame before the rows reload, so the pre-kill
    # frame still shows both rows `running`. The state database reads `running`
    # only once the batch resume has relaunched the pane: wait for it before any
    # check that the stale frame could meet.
    Then the state database contains session "batch-beta" with status "running"
    And the state database contains session "batch-gamma" with status "running"
    And deck client "A" screen contains "batch-beta running"
    And deck client "A" screen contains "batch-gamma running"
    And the private tmux session "deck_batch-beta" exists
    And the private tmux session "deck_batch-gamma" exists
    And the state database contains session "batch-alpha" with status "stopped"
    When deck client "A" exits cleanly

  @requirement-28-mark-bulk-actions
  Scenario: dd on a marked set deletes every marked session and one u restores the whole batch
    Given deck client "A" is started
    And 200 milliseconds pass
    And deck client "A" creates shell session "batch-dd-one"
    And deck client "A" creates shell session "batch-dd-two"
    When deck client "A" sends "k"
    And 100 milliseconds pass
    And deck client "A" sends "m"
    And 100 milliseconds pass
    And deck client "A" sends "j"
    And 100 milliseconds pass
    And deck client "A" sends "m"
    Then deck client "A" screen contains "batch-dd-one running"
    And deck client "A" row "batch-dd-one" is marked
    And deck client "A" screen contains "batch-dd-two running"
    And deck client "A" row "batch-dd-two" is marked
    When deck client "A" presses dd
    Then deck client "A" screen contains "Delete 2 marked sessions"
    And deck client "A" screen contains "batch-dd-one"
    And deck client "A" screen contains "batch-dd-two"
    When deck client "A" submits the open dialog
    Then the state database session "batch-dd-one" is tombstoned
    And the state database session "batch-dd-two" is tombstoned
    And deck client "A" screen contains "Deleted 2 sessions"
    When deck client "A" presses u
    Then deck client "A" screen contains "batch-dd-two"
    And the state database session "batch-dd-one" is not tombstoned
    And the state database session "batch-dd-two" is not tombstoned
    When deck client "A" exits cleanly

  @requirement-28-mark-bulk-actions
  Scenario: esc clears the mark set without acting on it
    Given deck client "A" is started
    And 200 milliseconds pass
    And deck client "A" creates shell session "batch-esc-one"
    And deck client "A" creates shell session "batch-esc-two"
    # Task 301 (requirement 52) auto-selects the just-created row, so after
    # both creates the selection sits on "batch-esc-two" (the second and
    # last one created), not "batch-esc-one" -- m below marks whichever row
    # is selected, so the surviving/killed pair is the opposite of what an
    # index-0-selects-first assumption would predict.
    When deck client "A" sends "m"
    And 100 milliseconds pass
    And deck client "A" closes the dialog with escape
    And 100 milliseconds pass
    And deck client "A" sends "x"
    Then the private tmux session "deck_batch-esc-two" does not exist
    And the private tmux session "deck_batch-esc-one" exists
    And the state database contains session "batch-esc-one" with status "running"
    When deck client "A" exits cleanly


  Scenario: settings' group-delete d branch routes through the same dd batch confirm and one u restores the whole batch (R131 part 2)
    Given deck client "A" is started
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    And deck client "A" sends "n"
    And deck client "A" sends "batch-group"
    And deck client "A" sends ""
    Then deck client "A" screen contains "created group batch-group"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" creates shell session "groups-delete-dd-one" into group "batch-group" with a fresh working directory labelled "groups-delete-dd-one"
    And deck client "A" creates shell session "groups-delete-dd-two" into group "batch-group" with a fresh working directory labelled "groups-delete-dd-two"
    And deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Groups"
    When deck client "A" sends "	"
    Then deck client "A" screen contains "batch-group"
    When deck client "A" sends "d"
    Then deck client "A" screen contains "2 session(s)"
    When deck client "A" sends "d"
    Then deck client "A" screen contains "Delete 2 marked sessions"
    And deck client "A" screen contains "groups-delete-dd-one"
    And deck client "A" screen contains "groups-delete-dd-two"
    When deck client "A" submits the open dialog
    Then the state database session "groups-delete-dd-one" is tombstoned
    And the state database session "groups-delete-dd-two" is tombstoned
    And deck client "A" screen contains "Deleted 2 sessions"
    # R131: the group row goes once the batch commits -- the operator asked
    # for "delete all N sessions", not for an empty group to be left behind.
    And the state database has no group named "batch-group"
    # One top-level u restores the whole batch (the sessions, not the group:
    # their group_id no longer resolves, which reads as default per R128).
    When deck client "A" presses u
    Then the state database session "groups-delete-dd-one" is not tombstoned
    And the state database session "groups-delete-dd-two" is not tombstoned
    And deck client "A" screen contains "groups-delete-dd-one"
    And deck client "A" screen contains "groups-delete-dd-two"
    And the state database has no group named "batch-group"
    # Both restored rows now sit under default: their group_id no longer
    # resolves, which R128 renders as default rather than vanishing. This
    # polling positive assertion has to land BEFORE the negative one below,
    # which reads the current frame without waiting.
    And deck client "A" screen contains "default  (2)"
    And deck client "A" screen does not contain "batch-group"
    When deck client "A" exits cleanly

  @requirement-499-delete-undo-archive-purge
  Scenario: a qwen session is deleted with undo, archived, and purged of its transcript file only
    Given a long-running fake "qwen" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates qwen session "qwen-life" with permission profile "safe"
    Then deck client "A" screen contains "qwen-life"
    When the first prompt "keep me" is typed into the qwen pane of session "qwen-life"
    Then the private tmux pane for session "qwen-life" shows "fake-qwen hook fired: Stop"
    And the fake "qwen" transcript of session "qwen-life" is captured as "qwen-life"
    When deck client "A" presses dd
    Then deck client "A" screen contains "Purge:"
    When deck client "A" submits the open dialog
    Then deck client "A" screen contains "press u to undo"
    And the state database session "qwen-life" is tombstoned
    When deck client "A" presses u
    Then deck client "A" screen contains "qwen-life"
    And the state database session "qwen-life" is not tombstoned
    When deck client "A" archives its selected session "qwen-life"
    Then the state database session "qwen-life" is archived
    When deck client "A" undoes the archive with u for "qwen-life"
    Then deck client "A" screen contains "qwen-life"
    And the state database session "qwen-life" is not archived
    And the transcript captured as "qwen-life" still exists byte-identical
    When deck client "A" presses dd
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Will delete:"
    When deck client "A" submits the open dialog
    Then the state database session "qwen-life" is tombstoned
    And the transcript captured as "qwen-life" is the only file gone from the agent's home
    When deck client "A" exits cleanly

  @requirement-499-delete-undo-archive-purge
  Scenario: an agy session is deleted with undo, archived, and purged of its transcript file only
    Given a long-running fake "agy" binary is on PATH for future deck clients
    And deck client "A" is started
    When deck client "A" creates agy session "agy-life" with permission profile "safe"
    Then deck client "A" screen contains "agy-life"
    When "keep me" is typed into the agy pane of session "agy-life"
    Then the private tmux pane for session "agy-life" shows "fake-agy hook fired: Stop"
    And the fake "agy" transcript of session "agy-life" is captured as "agy-life"
    When deck client "A" presses dd
    Then deck client "A" screen contains "Purge:"
    When deck client "A" submits the open dialog
    Then deck client "A" screen contains "press u to undo"
    And the state database session "agy-life" is tombstoned
    When deck client "A" presses u
    Then deck client "A" screen contains "agy-life"
    And the state database session "agy-life" is not tombstoned
    When deck client "A" archives its selected session "agy-life"
    Then the state database session "agy-life" is archived
    When deck client "A" undoes the archive with u for "agy-life"
    Then deck client "A" screen contains "agy-life"
    And the state database session "agy-life" is not archived
    And the transcript captured as "agy-life" still exists byte-identical
    When deck client "A" presses dd
    And deck client "A" cycles the open dialog's field right
    Then deck client "A" screen contains "Will delete:"
    When deck client "A" submits the open dialog
    Then the state database session "agy-life" is tombstoned
    And the transcript captured as "agy-life" is the only file gone from the agent's home
    When deck client "A" exits cleanly
