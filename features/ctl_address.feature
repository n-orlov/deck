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
