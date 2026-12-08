@requirement-33
Feature: The / list filter: by name, group and cwd, and the route back to an archived row (I-10, task 123; re-aimed off workspace by task 015/R129 part 4)

  SPEC.md:984/\u00a711.3, requirement 33: `/` filters the sidebar by name,
  group and cwd, incrementally as the query is typed, clearing on Esc.
  Archived rows (requirement 27) are hidden from store.ListSessions' own
  default view entirely, so the filter is the only way one is FOUND again
  (phase3-sessions-and-lifecycle.md item 33: "a stated filter term for
  archived, not a separate mode"). It is not the whole way back: SPEC.md
  :323-332 makes archived_at as reversible as deleted_at, so `U` on a row
  surfaced this way clears the flag (R71, issue #8) and returns it to the
  default list -- find it here, then unarchive it.

  @requirement-33-filter-by-name
  Scenario: / filters the list down to the one row whose name matches
    Given deck client "A" is started
    And deck client "A" creates shell session "filter-name-alpha"
    And deck client "A" creates shell session "filter-name-beta"
    When deck client "A" opens the list filter
    And deck client "A" types "filter-name-alpha" into the filter field
    Then deck client "A" screen contains "filter-name-alpha"
    And deck client "A" screen does not contain "filter-name-beta"
    When deck client "A" clears the list filter with escape
    Then deck client "A" screen contains "filter-name-beta"
    And deck client "A" exits cleanly

  @requirement-33-filter-edit-middle
  Scenario: / edits the query in its middle with the caret keys and the list re-narrows to the edited query
    # SPEC §11.11: the filter is the shared line editor, so a typo in the
    # middle of the query is fixed in place instead of retyping the line.
    Given deck client "A" is started
    And deck client "A" creates shell session "filter-edit-alpha"
    And deck client "A" creates shell session "filter-edit-beta"
    When deck client "A" opens the list filter
    And deck client "A" types "filter-edit-apha" into the filter field
    Then deck client "A" screen does not contain "filter-edit-beta"
    And deck client "A" screen does not contain "filter-edit-alpha"
    When deck client "A" presses left 3 times in the filter field
    And deck client "A" inserts "l" at the caret of the filter field
    Then deck client "A" screen contains "Filter: filter-edit-alpha"
    And deck client "A" filtered sidebar comes to list exactly one session row, named "filter-edit-alpha"
    And deck client "A" screen does not contain "filter-edit-beta"
    When deck client "A" clears the list filter with escape
    Then deck client "A" screen contains "filter-edit-beta"
    And deck client "A" exits cleanly

  @requirement-33-filter-by-cwd
  Scenario: / filters the list down to the one row whose cwd matches
    # internal/tui/filter_test.go's own unit tests construct sessions with
    # an explicit GroupName independent of CWD to prove the filter checks
    # each field independently; this scenario proves the cwd leg alone,
    # end to end through the real keystrokes.
    Given deck client "A" is started
    And deck client "A" creates shell session "filter-cwd-one" with a fresh working directory labelled "filter-cwd-target"
    And deck client "A" creates shell session "filter-cwd-two"
    When deck client "A" opens the list filter
    And deck client "A" types "filter-cwd-target" into the filter field
    Then deck client "A" screen contains "filter-cwd-one"
    And deck client "A" screen does not contain "filter-cwd-two"
    When deck client "A" clears the list filter with escape
    Then deck client "A" exits cleanly

  @requirement-33-filter-by-group
  Scenario: / filters the list down to the group whose name matches, hiding a group with no match and its header
    Given deck client "A" is started
    And deck client "A" creates shell session "filter-group-keep-a"
    And deck client "A" creates shell session "filter-group-keep-b"
    And deck client "A" creates shell session "filter-group-other"
    And the state database session "filter-group-keep-a" is in group "filter-target-group"
    And the state database session "filter-group-keep-b" is in group "filter-target-group"
    And the state database session "filter-group-other" is in group "filter-other-group"
    Then within one configured reconcile interval deck client "A" screen contains "filter-target-group"
    When deck client "A" opens the list filter
    And deck client "A" types "filter-target-group" into the filter field
    Then deck client "A" screen contains "filter-group-keep-a"
    And deck client "A" screen contains "filter-group-keep-b"
    And deck client "A" screen does not contain "filter-group-other"
    And deck client "A" screen does not contain "filter-other-group"
    When deck client "A" clears the list filter with escape
    Then deck client "A" screen contains "filter-group-other"
    And deck client "A" exits cleanly

  @requirement-33-filter-reaches-archived-row
  Scenario: the filter is the only route back to a row hidden by A archive
    Given deck client "A" is started
    And deck client "A" creates shell session "filter-archived-row"
    And deck client "A" archives its selected session "filter-archived-row"
    Then deck client "A" screen does not contain "filter-archived-row"
    When deck client "A" opens the list filter
    And deck client "A" types "filter-archived-row" into the filter field
    Then deck client "A" screen contains "filter-archived-row"
    And deck client "A" screen contains "Filter"
    When deck client "A" clears the list filter with escape
    Then deck client "A" exits cleanly

  @requirement-33-archive-round-trip
  Scenario: the whole round trip: A plus its confirm hides the row, / finds it, U and r bring it back live to the default list
    # R71 (issue #8) + R72 (issue #10) end to end, in the order an operator
    # meets them: the confirm that stops an accidental `A`, the archive that
    # takes the row out of the default list, the `/` filter that is the only
    # way to FIND it again, `U` to clear archived_at, and `r` to put a live
    # pane back under it -- finishing with no filter in force at all, so the
    # row is proven back in the plain default list rather than merely visible
    # inside a query that is still narrowing the sidebar. Every leg goes
    # through real keystrokes on the real pty: `A` opens the real dialog and
    # Enter submits it, and nothing here calls the archive/unarchive/resume
    # service directly.
    #
    # The target is created last because it is the auto-selected row
    # (requirement 52) that `A` then acts on; the bystander exists to prove
    # the filter really narrowed (it must vanish) and that clearing the
    # filter really restored the whole list (it must come back).
    Given deck client "A" is started
    And deck client "A" creates shell session "trip-bystander"
    And deck client "A" creates shell session "trip-target"
    Then the private tmux session "deck_trip-target" exists
    And the state database contains session "trip-target" with status "running"
    When deck client "A" presses A on its selected session "trip-target"
    Then deck client "A" screen contains "kills the live agent"
    And the state database session "trip-target" is not archived
    When deck client "A" submits the open dialog
    Then the state database session "trip-target" is archived
    And the private tmux session "deck_trip-target" does not exist
    And deck client "A" screen does not contain "trip-target"
    And deck client "A" screen contains "trip-bystander"
    When deck client "A" opens the list filter
    And deck client "A" types "trip-target" into the filter field
    And deck client "A" keeps the filter in force with enter
    Then deck client "A" screen contains "trip-target"
    And deck client "A" screen does not contain "trip-bystander"
    When deck client "A" unarchives its selected session "trip-target"
    Then the state database session "trip-target" is not archived
    When deck client "A" presses r on session "trip-target"
    Then the state database contains session "trip-target" with status "running"
    And the private tmux session "deck_trip-target" exists
    When deck client "A" opens the list filter
    And deck client "A" clears the list filter with escape
    Then deck client "A" screen does not contain "Filter:"
    And deck client "A" screen does not contain "in force"
    And deck client "A" screen contains "trip-target running"
    And deck client "A" screen contains "trip-bystander"
    And deck client "A" exits cleanly

  @requirement-33-dd-reaches-and-tombstones-an-archived-row
  Scenario: dd found through / tombstones an archived row, u returns it to the archived pool intact, and the reap removes it
    # internal/tui/filter.go's own comment used to call deleted_at != 0 AND
    # archived_at != 0 impossible. It is reachable exactly this way: A
    # archives (hidden from the default list), / is still the only route
    # back to it, and dd found through that route tombstones it without
    # ever clearing archived_at -- proven here through the real keystrokes,
    # the internal/store/tombstone_test.go store test exercises this same
    # round trip directly against the store API.
    # This scenario OBSERVES the tombstone and undoes it before the reap, so
    # the grace window must outlast those observations (two frame settles plus
    # a database read) even on a slow host; the 200ms reap-only window would
    # let the reap win that race. The window is a fixture, not an asserted
    # bound: the tombstone/undo/reap assertions below are unchanged.
    Given deck client "A" is started with a 2000 millisecond delete grace window
    And deck client "A" creates shell session "filter-dd-archived"
    And deck client "A" archives its selected session "filter-dd-archived"
    Then the state database session "filter-dd-archived" is archived
    When deck client "A" opens the list filter
    And deck client "A" types "filter-dd-archived" into the filter field
    And deck client "A" keeps the filter in force with enter
    Then deck client "A" screen contains "filter-dd-archived"
    When deck client "A" presses dd
    Then deck client "A" screen contains "archived record itself"
    When deck client "A" submits the open dialog
    Then deck client "A" screen contains "press u to undo"
    And the state database session "filter-dd-archived" is tombstoned
    When deck client "A" presses u
    Then deck client "A" screen contains "filter-dd-archived"
    And the state database session "filter-dd-archived" is not tombstoned
    And the state database session "filter-dd-archived" is archived
    When deck client "A" presses dd
    And deck client "A" submits the open dialog
    And 2500 milliseconds pass
    Then the state database session "filter-dd-archived" is reaped
    And deck client "A" exits cleanly

  @requirement-33-unarchive-from-filter-results
  Scenario: U inside the filter's results returns the archived row to the default list
    # R71 (issue #8): the way back out of `A` that resume's own refusal
    # names. The row is reachable ONLY through the filter, so this presses
    # a real U on the real narrowed list -- Enter first, since while the
    # text field has focus U is filter text, not a keymap key.
    Given deck client "A" is started
    And deck client "A" creates shell session "unarchive-bystander"
    And deck client "A" creates shell session "unarchive-target"
    And deck client "A" archives its selected session "unarchive-target"
    Then the state database session "unarchive-target" is archived
    And deck client "A" screen contains "unarchive-bystander"
    When deck client "A" opens the list filter
    And deck client "A" types "unarchive-target" into the filter field
    And deck client "A" keeps the filter in force with enter
    Then deck client "A" screen contains "unarchive-target"
    And deck client "A" screen does not contain "unarchive-bystander"
    When deck client "A" unarchives its selected session "unarchive-target"
    Then the state database session "unarchive-target" is not archived
    When deck client "A" opens the list filter
    And deck client "A" clears the list filter with escape
    Then deck client "A" screen contains "unarchive-target"
    And deck client "A" screen contains "unarchive-bystander"
    And deck client "A" exits cleanly

  @requirement-33-esc-clears-a-held-filter-without-reopening-the-field
  Scenario: esc clears a filter held in force at the plain list, with the text field never reopened
    # Task 027: `enter` closes the `/` text field but keeps the query (and
    # the narrowed list it produced) in force -- SPEC.md:318's own "esc
    # clearing" must also reach that held state at the plain top-level
    # list, not merely while the text field itself still has focus (every
    # other "clears the list filter with escape" step above reopens `/`
    # first). This is the one scenario in the file that does NOT reopen
    # the field before pressing escape -- it goes straight from the
    # held-filter state to a bare escape, exercising the top-level
    # keymap's own esc case instead of updateFilter's.
    Given deck client "A" is started
    And deck client "A" creates shell session "esc-hold-alpha"
    And deck client "A" creates shell session "esc-hold-beta"
    When deck client "A" opens the list filter
    And deck client "A" types "esc-hold-alpha" into the filter field
    And deck client "A" keeps the filter in force with enter
    Then deck client "A" screen contains "esc-hold-alpha"
    And deck client "A" screen does not contain "esc-hold-beta"
    When deck client "A" clears the list filter with escape
    Then deck client "A" screen contains "esc-hold-beta"
    And deck client "A" screen does not contain "in force"
    And deck client "A" exits cleanly
