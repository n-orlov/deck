@requirement-571-ctl-address
Feature: `deck -ctl` reaches a session of another profile by <profile>/<name> and <profile>/#<id> (SPEC §3.4)
  A call made in one profile that names `<profile>/<name>` does what
  `deck <profile> -ctl <verb> <name>` does, on that profile's own state, audit
  log and tmux socket. Both profiles here use the socket deck derives for them.

  Background:
    Given the profile "work" exists
    And deck runs use the tmux socket deck derives for each profile
    And a shell session "near" is created in the profile "default"
    And a shell session "far" is created in the profile "work"

  Scenario: wait, send, read and show from the default profile act on the other profile's session
    When I run deck with the arguments "-ctl wait work/far --timeout 20s" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "far: idle (status running)\n"
    When I run deck with the arguments "-ctl send work/far addressed-marker" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "far: sent\n"
    And the pane of session "far" of profile "work" on socket "deck-work" shows "addressed-marker"
    And the socket "deck" has no session "far"
    And the profile "work" records 1 "ctl.send" event and 1 audit line
    And the profile "default" records 0 "ctl.send" events and 0 audit lines
    And "-ctl read work/far" gives the same output and exit code as "work -ctl read far"
    And deck stdout contains "addressed-marker"
    And "-ctl show work/far" gives the same output and exit code as "work -ctl show far"
    And "-ctl show work/far --json" gives the same output and exit code as "work -ctl show far --json"
    And "-ctl show work/#{id}" with the id of session "far" of profile "work" gives the same output and exit code as "work -ctl show far"

  Scenario: stop, resume, rename and delete from the default profile act on the other profile's session
    Then the socket "deck-work" has the session "far"
    When I run deck with the arguments "-ctl stop work/far" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "far: stopped\n"
    And the socket "deck-work" has no session "far"
    And the socket "deck" has the session "near"
    When I run deck with the arguments "-ctl resume work/far" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "far: resumed\n"
    And the socket "deck-work" has the session "far"
    And the socket "deck" has no session "far"
    When I run deck with the arguments "-ctl rename work/far default/elsewhere" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "far: renamed to default/elsewhere\n"
    When I run deck with the arguments "-ctl delete work/default/elsewhere --yes" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "default/elsewhere: deleted\n"
    And the socket "deck-work" has no session "far"
    And the socket "deck" has the session "near"
    And the profile "work" records 1 "ctl.stop" event and 1 audit line
    And the profile "work" records 1 "ctl.resume" event and 1 audit line
    And the profile "work" records 1 "ctl.rename" event and 1 audit line
    And the profile "work" records 1 "ctl.delete" event and 1 audit line
    And the profile "default" records 0 "ctl.stop" events and 0 audit lines
    And the profile "default" records 0 "ctl.resume" events and 0 audit lines
    And the profile "default" records 0 "ctl.rename" events and 0 audit lines
    And the profile "default" records 0 "ctl.delete" events and 0 audit lines

  Scenario: prompt and answer from the default profile act on the dialog in the other profile's pane
    Given the fake "claude" agent that shows the folder-trust dialog is on PATH for deck runs
    And deck runs use the tmux socket deck derives for each profile
    And a claude session "asking" is created in the profile "work"
    Then the pane of session "asking" of profile "work" on socket "deck-work" shows "No, exit"
    And "-ctl prompt work/asking" gives the same output and exit code as "work -ctl prompt asking"
    And deck stdout contains "Yes, I trust this folder"
    And "-ctl prompt work/asking --json" gives the same output and exit code as "work -ctl prompt asking --json"
    When I run deck with the quoted arguments "-ctl answer work/asking 'Yes, I trust this folder'" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "asking: answered\n"
    And the fake "claude" agent's folder-trust dialog received one Down and one Enter
    And the profile "work" records 1 "ctl.answer" event and 1 audit line
    And the profile "default" records 0 "ctl.answer" events and 0 audit lines
