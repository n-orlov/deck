@requirement-572-ctl-move
Feature: `deck -ctl move` moves a stopped session to another profile (SPEC §3.4, §9.3)
  The session keeps its id, its conversation and how it is launched, and it
  resumes in the new profile on that profile's own tmux socket. Both profiles
  here use the socket deck derives for them.

  Background:
    Given the profile "work" exists
    And the long-running fake "claude" agent is on PATH for deck runs
    And deck runs use the tmux socket deck derives for each profile

  Scenario: a moved session resumes in the new profile and leaves nothing running or run behind
    Given a claude session "traveller" with permission "plan", a launch argument "launch-arg-marker" and a first message has run and stopped in the profile "default"
    And a dead pane of session "traveller" is retained on socket "deck"
    And the default profile's config.toml sets a post_destroy and an event hook that each leave a file
    And the row and the transcript of session "traveller" of profile "default" are remembered
    When I run deck with the arguments "-ctl move traveller --to-profile work" and a pipe on stdin
    Then deck exits with code 0
    And deck says only that "traveller" moved to profile "work"
    And the socket "deck" has no session "traveller"
    And neither the post_destroy nor the event hook has left a file
    And the transcript of session "traveller" has the same bytes
    And session "traveller" of profile "work" has the remembered id, conversation, cwd, permission and launch arguments
    And the profile "default" records 1 "ctl.move" event and 1 audit line
    And the profile "work" records 1 "ctl.move" event and 1 audit line
    When I run deck with the arguments "-ctl show traveller" and a pipe on stdin
    Then deck exits with code 3
    When I run deck with the arguments "-ctl resume traveller" and a pipe on stdin
    Then deck exits with code 3
    When I run deck with the arguments "work -ctl resume traveller" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "traveller: resumed\n"
    And the socket "deck-work" has the session "traveller"
    And the socket "deck" has no session "traveller"
    And the pane of session "traveller" of profile "work" was resumed with the remembered conversation, cwd, permission and launch arguments
    When I run deck with the arguments "work -ctl stop traveller" and a pipe on stdin
    Then deck exits with code 0
    When I run deck with the arguments "work -ctl move traveller --to-profile default" and a pipe on stdin
    Then deck exits with code 0
    And deck says only that "traveller" moved to profile "default"
    And session "traveller" of profile "default" has the remembered id, conversation, cwd, permission and launch arguments
    # Both hooks do leave their files in this profile, for a session of its own.
    When I run deck with the arguments "-ctl new --agent claude --name control" and a pipe on stdin
    Then deck exits with code 0
    When the released deck _hook receives "Notification" for session "control" using injected identity:
      | notification_type | permission_prompt |
    Then the event hook has left its file
    When I run deck with the arguments "-ctl delete control --yes" and a pipe on stdin
    Then deck exits with code 0
    And the post_destroy has left its file
