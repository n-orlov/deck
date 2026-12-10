@settings
Feature: The `,` settings takeover (requirement 48)
  SPEC §11.5's settings takeover is generated from
  internal/config.Schema, not a second, hand-written field list: every flat
  config.toml key is reachable and, where it has an in-place editor
  (toggle, bounded integer, cycled enum), editable; `/` searches every
  field's label AND description; ctrl+s writes through the atomic writer
  (task 012) and the file it leaves behind parses back to what the
  takeover showed; esc with unsaved changes prompts before discarding and
  never touches config.toml when it does; a key the environment already
  overrides is labelled honestly instead of pretending a save changed the
  running value; [env]'s restart-to-apply scope is stated on screen; and
  [notify] is a single honestly-unavailable entry, per §6.5/§11.5.
  None of this may ever create, delete or otherwise touch a session row
  (requirement 24) -- the takeover edits config.toml, nothing else.

  Scenario: every category and its schema-declared fields are reachable, including the honestly-unavailable [notify] entry
    Given deck client "A" is started
    When deck client "A" sends ","
    Then deck client "A" screen contains "Categories"
    And deck client "A" screen contains "Fields"
    And deck client "A" screen contains "General"
    And deck client "A" screen contains "Allow Yolo"
    And deck client "A" screen contains "Stale After"
    And deck client "A" screen contains "Capture Min Interval"
    When deck client "A" sends "j"
    Then deck client "A" screen contains "UI"
    And deck client "A" screen contains "Theme"
    And deck client "A" screen contains "Ascii"
    And deck client "A" screen contains "Mouse"
    And deck client "A" screen contains "Recent Cwd Limit"
    When deck client "A" sends "j"
    Then deck client "A" screen contains "Environment Variables"
    When deck client "A" sends "j"
    Then deck client "A" screen contains "Notify"
    And deck client "A" screen contains "Notification Rules: unavailable this phase"
    When deck client "A" sends "	"
    And deck client "A" sends ""
    Then deck client "A" screen contains "Notification Rules: unavailable this phase"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" exits cleanly

  Scenario: a toggle and a bounded integer are edited in place and ctrl+s writes config.toml to match what the takeover showed
    Given deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "	"
    Then deck client "A" screen contains "Allow Yolo: Off"
    When deck client "A" sends ""
    Then deck client "A" screen contains "Allow Yolo: On"
    When deck client "A" sends "j"
    # steer 017 item 2 inserted yolo_default between allow_yolo and
    # stale_after in the schema (internal/config/schema.go): a second "j"
    # is needed to land on Stale After now.
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Stale After: 45 seconds (min 1)"
    When deck client "A" sends "+"
    Then deck client "A" screen contains "Stale After: 46 seconds (min 1)"
    When deck client "A" sends ""
    Then deck client "A" screen contains "saved "
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    And the scenario's config.toml parses with allow_yolo true
    And the scenario's config.toml parses with stale_after "46s"
    When deck client "A" exits cleanly

  Scenario: yolo_default is On but inert while allow_yolo stays off, and the settings row itself says so (steer 020 item 2)
    # steer 020 item 2: this is the black-box half of the operator-mandated
    # "yolo_default=true with allow_yolo=false is a stated, visible
    # inconsistency ... settings says so on the row" requirement (SPEC.md
    # §5/§6.5). internal/tui/settings_test.go and create_yolo_test.go
    # already cover it via internal/tui directly; this scenario closes the
    # gap that no Gherkin scenario read the row a real user would see.
    Given the deck config defaults new sessions to yolo without allowing it
    # Same 220-column rationale as permission_modes.feature's create-modal
    # scenarios: settings.settingsView() sizes its field panel off the
    # whole terminal width, and the default 100-column harness width
    # truncates this row's text before "no effect yet" -- a wider
    # viewport asserts the exact text at a stable width instead.
    And deck client "A" is started with terminal size 220x30
    When deck client "A" sends ","
    And deck client "A" sends "	"
    Then deck client "A" screen contains "Allow Yolo: Off"
    When deck client "A" sends "j"
    Then deck client "A" screen contains "Yolo Default: On (inert: allow_yolo is off, so this has no effect yet)"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" exits cleanly

  Scenario: `/` finds a field only its description mentions, and enter jumps both lists onto it
    Given deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "/"
    Then deck client "A" screen contains "Search: "
    When deck client "A" sends "scrollback"
    Then deck client "A" screen contains "Capture Min Interval"
    And deck client "A" screen does not contain "Allow Yolo"
    When deck client "A" sends ""
    Then deck client "A" screen contains "Capture Min Interval: 5 seconds (min 1)"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" exits cleanly

  Scenario: esc with an unsaved change prompts to discard, and discarding leaves config.toml exactly as it was
    Given deck client "A" is started
    And the scenario's config.toml is captured as "before"
    When deck client "A" sends ","
    And deck client "A" sends "	"
    And deck client "A" sends ""
    Then deck client "A" screen contains "Allow Yolo: On"
    When deck client "A" sends ""
    Then deck client "A" screen contains "discard unsaved changes"
    When deck client "A" sends "y"
    Then deck client "A" screen contains "deck - sessions"
    And the scenario's config.toml still matches the captured "before"
    When deck client "A" exits cleanly

  Scenario: an environment-overridden field is labelled honestly and a save never pretends the running value moved
    Given deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Ascii: Off (file value; overridden by DECK_ASCII, running: On)"
    And deck client "A" screen contains "Overridden by environment: DECK_ASCII is set, so the running"
    When deck client "A" sends ""
    Then deck client "A" screen contains "Ascii: On (file value; overridden by DECK_ASCII, running: On)"
    When deck client "A" sends ""
    Then deck client "A" screen contains "saved "
    And deck client "A" screen contains "Ascii: On (file value; overridden by DECK_ASCII, running: On)"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" exits cleanly

  Scenario: saving with ctrl+s and no edit leaves an environment-overridden flat key's own file value untouched (requirement 21)
    Given the scenario's config.toml is written with:
      """
      [ui]
      ascii = false
      """
    And deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Ascii: Off (file value; overridden by DECK_ASCII, running: On)"
    When deck client "A" sends ""
    Then deck client "A" screen contains "saved "
    And deck client "A" screen contains "Ascii: Off (file value; overridden by DECK_ASCII, running: On)"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    And the scenario's config.toml parses with ascii false
    When deck client "A" exits cleanly

  Scenario: saving an edit that moves away from an env-overridden field's running value leaves the running client unaffected (requirement 21 correction, operator steer 008-envoverride-applylive.md)
    Given the scenario's config.toml is written with:
      """
      [ui]
      ascii = true
      """
    And deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Ascii: On (file value; overridden by DECK_ASCII, running: On)"
    When deck client "A" sends ""
    Then deck client "A" screen contains "Ascii: Off (file value; overridden by DECK_ASCII, running: On)"
    When deck client "A" sends ""
    Then deck client "A" screen contains "saved "
    And deck client "A" screen contains "Ascii: Off (file value; overridden by DECK_ASCII, running: On)"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    And deck client "A" screen contains "+"
    And deck client "A" screen does not contain "╭"
    And the scenario's config.toml parses with ascii false
    When deck client "A" exits cleanly

  Scenario: the [env] table states its restart-to-apply scope on screen
    Given deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Environment Variables: 0 entries"
    And deck client "A" screen contains "Kind: list-of-strings · Scope: restart-to-apply"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" exits cleanly

  Scenario: a restart-to-apply flat key states so in its own on-screen description, not only its Scope label (requirement 19)
    Given deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "	"
    And deck client "A" sends "j"
    # steer 017 item 2 inserted yolo_default between allow_yolo and
    # stale_after in the schema (internal/config/schema.go): a second "j"
    # is needed to land on Stale After now.
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Stale After: 45 seconds (min 1)"
    And deck client "A" screen contains "Kind: integer · Scope: restart-to-apply"
    And deck client "A" screen contains "Restart-to-apply: saving here writes config"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" exits cleanly

  Scenario: a settings takeover save of ui.theme changes the running client's own render live, read per cell (requirement 19)
    Given the scenario's config.toml selects theme "empire"
    And deck client "A" is started with colour enabled
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    Then deck client "A" screen contains "Theme: empire"
    And deck client "A" cell at row 0 column 0 has foreground token "border"
    # settingsThemeOptions cycles the sorted built-in name list
    # (theme.Builtins(), alphabetical): amber, cobalt, daylight, empire,
    # gruvbox-dark, high-contrast, matrix, parchment, solarized-dark. From
    # "empire" the "-" below lands on "daylight" one step BACKWARD. A future
    # built-in theme whose name sorts between "daylight" and "empire" would
    # need this comment (and the "-" below) revisited again.
    When deck client "A" sends "-"
    Then deck client "A" screen contains "Theme: daylight"
    When deck client "A" sends ""
    Then deck client "A" screen contains "saved "
    And deck client "A" cell at row 0 column 0 has foreground token "border"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" exits cleanly

  Scenario: selecting a new built-in theme in settings paints the screen with it, read per cell (R211)
    Given the scenario's config.toml selects theme "empire"
    And deck client "A" is started with colour enabled
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    Then deck client "A" screen contains "Theme: empire"
    # "+" from empire steps FORWARD through the sorted built-in names to
    # gruvbox-dark, one of the four R211 themes.
    When deck client "A" sends "+"
    Then deck client "A" screen contains "Theme: gruvbox-dark"
    When deck client "A" sends ""
    Then deck client "A" screen contains "saved "
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    And deck client "A" text "deck" has foreground "#fabd2f"
    And deck client "A" text "deck" has foreground token "title"
    And deck client "A" cells at row 0 columns 0 to 99 have background token "background"
    # The list is the focused panel, so its corner carries border_focus.
    And deck client "A" cell at row 0 column 0 has foreground token "border_focus"
    When deck client "A" exits cleanly

  Scenario: driving every key the takeover binds leaves the session set untouched
    Given deck client "A" is started
    When deck client "A" creates shell session "keep-a"
    And deck client "A" creates shell session "keep-b"
    Then the state database contains session "keep-a"
    And the state database contains session "keep-b"
    And the state database has exactly 2 sessions
    When deck client "A" sends ","
    And deck client "A" sends "	"
    And deck client "A" sends ""
    And deck client "A" sends "j"
    And deck client "A" sends "+"
    And deck client "A" sends "j"
    And deck client "A" sends "-"
    And deck client "A" sends "	"
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    And deck client "A" sends "+"
    And deck client "A" sends "/"
    And deck client "A" sends "mouse"
    And deck client "A" sends ""
    And deck client "A" sends ""
    And deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    And the state database contains session "keep-a"
    And the state database contains session "keep-b"
    And the state database has exactly 2 sessions
    When deck client "A" exits cleanly

  Scenario: the mouse cannot cancel the takeover, attach the session it covers, or change the selected session while it is open (requirement 24)
    Given deck client "A" is started
    And the scenario's config.toml is captured as "before-settings-mouse"
    When deck client "A" creates shell session "mouse-guard"
    Then the state database contains session "mouse-guard"
    And the state database has exactly 1 sessions
    # Settle by name before the takeover opens (task cure-01-02, R150): the
    # takeover hides the row, but a still-"starting" shell promoting to
    # "running" in the background (SPEC SS7) after the baseline below is
    # captured is still a change the reconcile loop could make between the
    # capture and the later byte-exact compare.
    And within one configured reconcile interval deck client "A" row "mouse-guard" contains "running"
    When deck client "A" sends ","
    Then deck client "A" screen contains "Categories"
    When deck client "A" captures its frame as "settings-open-mouse"
    # column 5 row 4: inside the categories panel, the exact cell the
    # hidden sidebar's "mouse-guard" row occupies underneath the takeover
    # (proven separately, before opening settings, in the mouse-gate unit
    # test's own findRow helper: internal/tui/mouse_test.go). A click,
    # double-click and wheel scroll all land here.
    And deck client "A" clicks at column 5 row 4
    And deck client "A" double-clicks at column 5 row 4
    And deck client "A" scrolls the wheel down at column 5 row 4
    Then deck client "A" frame still matches the captured "settings-open-mouse" frame
    And deck client "A" screen contains "Categories"
    And the state database contains session "mouse-guard"
    And the state database has exactly 1 sessions
    And the state database session "mouse-guard" has 0 attached events
    And the scenario's config.toml still matches the captured "before-settings-mouse"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" exits cleanly

  Scenario: adding an [env] entry and saving with ctrl+s round-trips through config.toml, preserving keys and sections the takeover does not understand (requirement 17)
    Given the scenario's config.toml is written with:
      """
      allow_yolo = false
      some_future_key = "whatever"

      [ui]
      mouse = true
      some_future_ui_key = 7

      [notify]
      webhook = "https://example.invalid/hook"

      [[notify.rule]]
      match = "idle"

      [[notify.rule]]
      match = "error"
      """
    And deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    And deck client "A" sends ""
    Then deck client "A" screen contains "+ add entry"
    When deck client "A" sends ""
    And deck client "A" sends "GREETING"
    And deck client "A" sends "	"
    And deck client "A" sends "hello"
    And deck client "A" sends ""
    Then deck client "A" screen contains "GREETING=hello"
    When deck client "A" sends ""
    And deck client "A" sends ""
    Then deck client "A" screen contains "saved "
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    And the scenario's config.toml parses with env "GREETING" set to "hello"
    And the scenario's config.toml parses with allow_yolo false
    And the scenario's config.toml parses with mouse true
    And the scenario's config.toml contains the raw text:
      """
      some_future_key = "whatever"
      """
    And the scenario's config.toml contains the raw text:
      """
      some_future_ui_key = 7
      """
    And the scenario's config.toml contains the raw text:
      """
      webhook = "https://example.invalid/hook"
      """
    And the scenario's config.toml contains the raw text:
      """
      match = "idle"
      """
    And the scenario's config.toml contains the raw text:
      """
      match = "error"
      """
    And the scenario's config.toml contains "[[notify.rule]]" exactly 2 times
    When deck client "A" exits cleanly

  Scenario: discarding an unsaved [env] edit leaves config.toml exactly as it was (requirement 17)
    Given deck client "A" is started
    And the scenario's config.toml is captured as "before-env-discard"
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    And deck client "A" sends ""
    And deck client "A" sends ""
    And deck client "A" sends "DISCARD_ME"
    And deck client "A" sends "	"
    And deck client "A" sends "temp"
    And deck client "A" sends ""
    Then deck client "A" screen contains "DISCARD_ME=temp"
    When deck client "A" sends ""
    And deck client "A" sends ""
    Then deck client "A" screen contains "discard unsaved changes"
    When deck client "A" sends "y"
    Then deck client "A" screen contains "deck - sessions"
    And the scenario's config.toml still matches the captured "before-env-discard"
    When deck client "A" exits cleanly

  @requirement-17-clear-recent-cwds-history
  Scenario: settings offers clearing the recent-directory history, and clearing it costs only the prefill, never a session
    Given deck client "A" is started
    When deck client "A" creates shell session "clear-recent-seed" with a fresh working directory labelled "crs"
    And deck client "A" opens the create modal
    Then deck client "A" screen contains the directory labelled "crs"
    # "(last used) " also prefixes the Agent field's help (R85, task 024,
    # internal/tui/tui.go:6486-6516) with the identical literal, so this
    # must pin the cwd row's own help text, not just the shared prefix, or
    # it is satisfied by the Agent row regardless of whether the cwd
    # prefill it is actually about is present.
    And deck client "A" screen contains "(last used) the session's cwd"
    When deck client "A" closes the create modal
    And deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    # task 215 inserted preview_fit between mouse and recent_cwd_limit in
    # the ui section (internal/config/schema.go): a sixth "j" was needed to
    # land on Clear Recent Cwds. Task 303 then inserted ui.sort_order
    # after recent_cwd_limit and before this synthetic Clear Recent Cwds
    # entry (settingsCategories appends it last in the "ui" category), so
    # a SEVENTH "j" was needed. ui.preview_paint (SPEC §11.3) then
    # landed after preview_fit, making it EIGHT. Task 012 (R129 part 2)
    # then removed `[ui] group_by_workspace` entirely, dropping it back to
    # SEVEN. Phase 4c task 001 then added `[ui] default_group_first`, which
    # the UI category renders after sort_order and before this synthetic
    # Clear Recent Cwds entry, so it is EIGHT again -- without this eighth
    # "j" the cursor stops on "Default Group First" and enter toggles that
    # flag instead of clearing the history. GH #52 then added
    # `[ui] attach_on_new` and `[ui] attach_on_resume` after
    # default_group_first, making it TEN. GH #62 then added
    # `[ui] attach_on_click` beside them, making it ELEVEN. GH #67 then
    # added `[ui] select_on_drag` after it, making it TWELVE. Task 014 (R283)
    # then added `[ui] note_timeout` after it, making it THIRTEEN. Task 004 (R306) then added `[ui] output_bucket`
    # after it, making it FOURTEEN. Grep this
    # feature file before adding any future ui.* schema field or
    # settings-only entry.
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Clear Recent Cwds: press enter/space to clear now"
    When deck client "A" sends ""
    Then deck client "A" screen contains "cleared recent directory history"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" opens the create modal
    # Same disambiguation as above: the Agent row can legitimately still
    # say "(last used)" here (its own last-used memory is untouched by
    # clearing recent cwds), so the bare literal would pass even if the
    # cwd prefill this scenario is actually testing had not been cleared.
    Then deck client "A" screen does not contain "(last used) the session's cwd"
    And deck client "A" screen does not contain the directory labelled "crs"
    When deck client "A" closes the create modal
    And deck client "A" creates shell session "clear-recent-after" with a fresh working directory labelled "cra"
    Then the state database contains session "clear-recent-seed"
    And the state database contains session "clear-recent-after"
    And the state database has exactly 2 sessions
    When deck client "A" exits cleanly

  Scenario: creating a group in the settings takeover appears in the sidebar once a session joins it (R131 part 1)
    Given deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Groups"
    When deck client "A" sends "	"
    And deck client "A" sends "n"
    And deck client "A" sends "tooling"
    And deck client "A" sends ""
    Then deck client "A" screen contains "created group tooling"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" creates shell session "groups-into-tooling" into group "tooling" with a fresh working directory labelled "groups-into-tooling"
    # A sidebar group header reads "<name>  (<members>)": the session's own
    # title holds "tooling" too, so only the header form proves the group row.
    Then deck client "A" screen contains "tooling  (1)"
    And deck client "A" screen contains "groups-into-tooling"
    When deck client "A" exits cleanly

  Scenario: deleting an empty group in settings removes it with no confirm prompt (R131 part 2)
    Given deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Groups"
    When deck client "A" sends "	"
    And deck client "A" sends "n"
    And deck client "A" sends "empty-one"
    And deck client "A" sends ""
    Then deck client "A" screen contains "created group empty-one"
    When deck client "A" sends "d"
    Then deck client "A" screen contains "deleted empty group empty-one"
    And deck client "A" screen does not contain "moves them to default"
    And deck client "A" screen contains "no groups yet"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" exits cleanly

  Scenario: deleting a non-empty group in settings offers moving members to default or the same dd confirm (R131 part 2)
    Given deck client "A" is started
    When deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    Then deck client "A" screen contains "Groups"
    When deck client "A" sends "	"
    And deck client "A" sends "n"
    And deck client "A" sends "tidy-up"
    And deck client "A" sends ""
    Then deck client "A" screen contains "created group tidy-up"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    When deck client "A" creates shell session "groups-delete-move" into group "tidy-up" with a fresh working directory labelled "groups-delete-move"
    And deck client "A" sends ","
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "j"
    And deck client "A" sends "	"
    Then deck client "A" screen contains "tidy-up"
    When deck client "A" sends "d"
    Then deck client "A" screen contains "1 session(s)"
    And deck client "A" screen contains "moves them to default"
    When deck client "A" sends "m"
    Then deck client "A" screen contains "moved to default"
    When deck client "A" sends ""
    Then deck client "A" screen contains "deck - sessions"
    And deck client "A" screen does not contain "tidy-up"
    And deck client "A" screen contains "groups-delete-move"
    And the state database session "groups-delete-move" is not tombstoned
    When deck client "A" exits cleanly

  Scenario: "," opens Settings and "," closes it again, named beside esc in the footer (R199, #63)
    Given deck client "A" is started
    When deck client "A" sends ","
    Then deck client "A" screen contains "Categories"
    And deck client "A" screen contains "esc/, close"
    When deck client "A" sends ","
    Then deck client "A" screen contains "deck - sessions"
    And deck client "A" screen does not contain "Categories"
    When deck client "A" exits cleanly
