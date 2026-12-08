// deck CI on the homelab Jenkins: multibranch job deck/ci (see docs/ci.md).
//
// agent none: Prepare on one phone builds the CI image and reads
// ci/shard-plan.json, then ONE parallel map fans the suite out into the plan's unit-NN and
// features-NN shards beside the Lint and Allure smoke lanes (and, nightly,
// three Stability runs at its head, one per DISTINCT phone), each branch on its own node with its own checkout,
// clean, image build and result stash. Merge + Quality unstashes every
// shard's results, unions them with ci/merge.sh and gates the union with
// ci/quality.sh, so the build finishes near its slowest shard plus a short
// merge instead of the summed sequential suite.
//
// The stage view is fixed: every stage any build can run -- Prepare,
// Stability runs 1-3, each plan shard, Lint, Allure smoke, Merge + Quality -- is
// declared in one order on every build, stage() its branch's first step
// before it asks for a node. A stage outside this build's scope (Prepare
// failed, the extended lane off, ONLY_STAGES) still appears, its body
// echoing why it was skipped. ONLY_STAGES runs chosen stages alone; such a
// partial build never merges, never gates and never writes a release
// candidate.
//
// main also runs nightly (03:17) in the extended lane (-race on every shard,
// fresh vulnerability databases, three clean-state stability runs), which the
// EXTENDED parameter asks for on demand. A fully green main build archives
// ci-results/release-candidate.json, which the separate deck/release job
// (Jenkinsfile.release) releases from; this job never releases. Reports are
// Jenkins HTML reports on the build page ("Allure", "CI summary"), built in
// post { always } on a controller node of its own so a red build still has
// them; no stage relies on another stage's node or workspace.
//
// Everything Go runs in the deck-ci image through ci/run.sh, like a local
// run; only Allure (needs the agent's JRE) and ci/stability.sh (starts its
// own ci/run.sh siblings) run on the agent itself.
//
// Every node block runs through twoTries (R475): a try that acquired a node
// and failed runs once more on a DIFFERENT phone, so one bad phone cannot
// fail the same block twice; an abort or a first try that never acquired a
// node is never retried. The block's own bound applies per try inside the
// helper; the retry's wait for another phone has its own RETRY_AGENT_MINUTES
// queue deadline with a plain-label fallback.
//
// Per-node IO exclusion (R476): inside the node block, a features shard or a
// stability run locks BOTH of its node's two ephemeral IO slots at once
// (exclusive -- the sub-second tmux/SQLite deadlines never share a phone),
// while a unit shard, Lint or Allure smoke locks ONE (the slot its executor
// names), so two shared stages still share a phone. The slots are named by
// NODE_NAME, never build-wide, and are shared across builds and jobs alike.
//
// Per-node workspace cleanup (R477, deck-37): every node block leaves no
// workspace behind, and never touches another block's. Both twoTries node
// bodies wrap the stage body in try/finally, and the finally calls
// cleanWorkspace: it deletes ONLY this block's own allocation -- $WORKSPACE
// is exactly the workspace Jenkins leased to it (the base name, or @2/@3
// when a concurrent block on the same agent holds the base). The @libs
// sibling goes through one sh step, then the workspace itself and its @tmp
// sibling through deleteDir() file operations once that step has completed
// (a running sh step whose workspace disappears mid-step fails), on pass,
// failure and abort alike -- including the post nodes (reports, release
// candidate, Telegram, retry record, summary publish), the controller nodes
// of the build. It never deletes
// $WORKSPACE@2: on a shared agent that sibling is another concurrent block's
// live workspace. The per-agent caches are never removed: the
// deck-go-cache-jenkins Docker volume and ~/.cache/deck-allure live outside
// the workspace and survive. A cleanup that cannot finish says so and never
// fails the build.
//
// Telegram: notifyTelegram from the homelab shared library
// (github.com/n-orlov/jenkins-library), in post { cleanup }. The build's LAST
// node blocks are 'retry record' then 'summary publish', after Telegram, in
// the SAME script's nested finallys (R475): 'retry record' rewrites and
// archives the complete retried-stages record once every other node block
// -- including the post nodes and itself -- has finished; 'summary publish'
// then publishes the CI summary from the SETTLED record, after the retry
// record's own outcome is known (a failed retry's provisional entry is
// already removed), with publishHTML as its last step -- so no publication
// ever carries a provisional recovery, and a persistent archive failure in
// 'retry record' still leaves the summary published. The finallys run even
// when Telegram or the retry record fails on both tries (a thrown error
// would otherwise skip the rest of cleanup); the failure still propagates
// afterwards and reds the build.
@Library('homelab') _

import groovy.transform.Field

// The plan Prepare read, and each shard's verdict, shared between Prepare,
// the parallel map and Merge + Quality. @Field so the branch factories below
// see them (a script-level def would be local to run()).
@Field def shardPlan = []
@Field def shardResults = [:]
// R475: the second try's agent-wait allowance (minutes) on top of the block's
// own bound, and the stages that passed only on their second try.
@Field def RETRY_AGENT_MINUTES = 20
@Field def retriedStages = []
// R476: the per-node IO slot count. Two ephemeral lockable slots per node
// (deck-io-<NODE_NAME>-0/-1), shared across builds and jobs alike.
@Field def IO_SLOTS = 2
// R478: the phones this build's stability runs have claimed. A stability run
// claims its phone at allocation (claimPhone) and keeps the claim for the
// whole build, and every stability node ask excludes the claimed phones
// (nodeLabel), so the three runs land on three DISTINCT phones -- never two
// runs serialized on one phone by the IO lock. Gate shards and lanes do not
// claim: they share phones through R476's IO slots. Prepare's own phone
// (env.PREPARE_NODE, recorded by the successful Prepare attempt) is reserved
// the same way: no stability run schedules there on its first try, its retry
// or the retry's plain-label fallback, and an allocation that lands there
// anyway is rejected (claimPhone) and re-asked.
@Field def stabilityNodes = []

pipeline {
  agent none

  options {
    ansiColor('xterm')
    timestamps()
    buildDiscarder(logRotator(numToKeepStr: '30'))
    disableConcurrentBuilds()
    skipDefaultCheckout()
    timeout(time: 200, unit: 'MINUTES')   // ceiling; stages carry their own
    // deck/release reads release-candidate.json; this job's own next build
    // reads allure-history/ (patterns match the copier's absolute name).
    copyArtifactPermission('/deck/release,/deck/ci/*')
  }

  parameters {
    booleanParam(name: 'EXTENDED', defaultValue: false,
                 description: 'Extended CI: -race, fresh vulnerability databases, stability runs')
    string(name: 'ONLY_STAGES', defaultValue: '',
           description: 'Run only these stages (Prepare always runs): comma or space separated shard ids (unit-02, features-01), the selections unit / features, lane ids (lint, allure-smoke, stability-1..3, stability), or the groups gate / extended. Naming extended or a stability run turns the extended lane on. A name no stage answers to fails the build. A partial build never writes release-candidate.json. Empty: every stage the build runs anyway')
  }

  triggers {
    cron(env.BRANCH_NAME == 'main' ? '17 3 * * *' : '')
  }

  environment {
    DECK_CI_OUT = 'ci-results'
    DECK_CI_CACHE_VOLUME = 'deck-go-cache-jenkins'
    DECK_CI_RUN_URL = "${env.BUILD_URL}"
    DECK_CI_BUILD_NAME = "${env.JOB_NAME} #${env.BUILD_NUMBER}"
  }

  stages {
    // One phone: checkout, the nightly/EXTENDED decision, the shard plan and
    // this node's CI image. Nothing else shares its workspace.
    stage('Prepare') {
      steps {
        catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
          script {
            twoTries('Prepare') {
              // R478: the successful attempt's physical node, recorded for
              // the build: every stability run excludes it (nodeLabel) and
              // rejects it after allocation (claimPhone). A failed attempt's
              // record is overwritten by the retry's; a Prepare that fails
              // both tries skips every stability run anyway.
              env.PREPARE_NODE = env.NODE_NAME
              def scmVars = checkout scm
              // The workspace persists between builds: start from the checkout alone.
              sh 'git clean -ffdxq'
              // The image FIRST: the plan reader below runs through
              // ci/run.sh, which exits 1 without deck-ci:local -- a fresh
              // agent has no image, so a plan-first Prepare fails both
              // tries without ever building it.
              sh 'ci/jenkins-image.sh'
              // The plan is data: one branch per shard it names, never a
              // hand-written stage list. -print emits id/kind/members TSV
              // (the CI image carries no JSON parser); a bad line fails
              // Prepare. A Prepare that fails before this read still leaves
              // Gate every shard name: Gate falls back to the checked-in
              // plan on the controller (trustedPlanIds, no node needed).
              def lines = sh(returnStdout: true, script: 'ci/run.sh go run ./ci/shardplan -print ci/shard-plan.json').trim().split('\n')
              shardPlan = []
              for (int i = 0; i < lines.size(); i++) {
                def f = lines[i].trim().split('\t')
                if (f.size() != 3 || !(f[0] ==~ /^(unit|features)-[0-9]+$/) || f[2] == '') {
                  error('the shard plan printed a line that is not a shard: ' + lines[i])
                }
                shardPlan << [id: f[0], kind: f[1], members: f[2].split(',')]
              }
              if (shardPlan.isEmpty()) {
                error('ci/shard-plan.json names no shards')
              }
              echo shardPlan.size() + ' shards in the plan'
              // A selection that names nothing this build knows is a typing
              // mistake, never a green empty build.
              def known = ['unit', 'features', 'gate', 'extended', 'lint', 'allure-smoke', 'stability', 'stability-1', 'stability-2', 'stability-3']
              for (int i = 0; i < shardPlan.size(); i++) {
                known << shardPlan[i].id
              }
              def named = onlyStages()
              def unknown = []
              for (int i = 0; i < named.size(); i++) {
                if (!known.contains(named[i])) {
                  unknown << named[i]
                }
              }
              if (unknown) {
                error('ONLY_STAGES names ' + unknown + ', which no stage of this build answers to; known: ' + known)
              }
              def nightly = params.EXTENDED || onlyStagesNamesExtended() || !currentBuild.getBuildCauses('hudson.triggers.TimerTrigger$TimerTriggerCause').isEmpty()
              env.CI_NIGHTLY = nightly ? 'true' : 'false'
              // Pipeline-global: every shard's ci/run.sh ci/suite.sh inherits it.
              env.DECK_CI_GO_EXTRA_FLAGS = nightly ? '-race' : ''
              // `agent none` leaves env.GIT_COMMIT unset: the checkout's
              // return map on this node is where the built sha comes from.
              env.DECK_CI_SHA = scmVars.GIT_COMMIT
              if (nightly) {
                currentBuild.description = 'extended (-race, stability)'
              }
            }
          }
        }
        script {
          env.PREPARE_FAILED = currentBuild.currentResult == 'FAILURE' ? 'true' : 'false'
        }
      }
    }

    // ONE parallel map: every plan shard plus the fixed lanes, all started
    // together. Every stage any build can run is declared here in one fixed
    // order -- the nightly Stability runs 1-3 at the head (R478: the first
    // entries, no dependency on the gate), then the plan's shards, Lint
    // and Allure smoke -- whether or not this build runs it: a stage out of
    // scope (outOfScope,
    // skippedBranch) still appears with a body saying why. Each running
    // branch is self-contained (shardBranch/lintBranch/allureSmokeBranch/
    // stabilityRunBranch below), stage() its first step before the node ask.
    stage('Gate') {
      steps {
        script {
          def declared = shardPlan
          if (declared.isEmpty()) {
            // Prepare failed before it could read the plan: the checked-in
            // plan still names every shard stage. readTrusted reads it on the
            // controller, no node needed, so even a lost phone leaves the
            // fixed view complete (every entry below is skipped anyway).
            def ids = trustedPlanIds()
            for (int i = 0; i < ids.size(); i++) {
              declared << [id: ids[i], kind: ids[i].startsWith('unit-') ? 'unit' : 'features', members: []]
            }
          }
          if (env.PREPARE_FAILED == 'true') {
            echo 'Prepare failed: every stage of the map is declared and skipped'
          }
          def branches = [:]
          // R478: the three Stability runs are the map's FIRST entries --
          // inserted before the plan's shard branches and the lanes, so
          // they start at the head of the map with no dependency on the
          // gate (each asks its own exclusive node right away).
          for (int n = 1; n <= 3; n++) {
            // .toString(): the selectors are plain Strings, and Groovy's
            // List.contains uses String.equals, which never matches an
            // interpolated GString -- "stability-${n}" alone would select
            // no run however ONLY_STAGES spells it.
            def whyRun = outOfScope(["stability-${n}".toString(), 'stability', 'extended'], true)
            branches["Stability run ${n}".toString()] = whyRun ? skippedBranch("Stability run ${n}".toString(), whyRun) : stabilityRunBranch(n)
          }
          for (int i = 0; i < declared.size(); i++) {
            def why = outOfScope([declared[i].id, declared[i].kind, 'gate'], false)
            branches[declared[i].id] = why ? skippedBranch(declared[i].id, why) : shardBranch(declared[i])
          }
          def whyLint = outOfScope(['lint', 'gate'], false)
          branches['Lint'] = whyLint ? skippedBranch('Lint', whyLint) : lintBranch()
          def whySmoke = outOfScope(['allure-smoke', 'gate'], false)
          branches['Allure smoke'] = whySmoke ? skippedBranch('Allure smoke', whySmoke) : allureSmokeBranch()
          parallel branches
        }
      }
    }

    // The union, and the gates on it: unstash every shard's results into its
    // own directory, merge them into the whole-suite artifact set, print the
    // shard verdict count and gate the merged profile. A shard that never
    // stashed contributes nothing and its packages fail the coverage gate.
    // A nonzero script exit is retryable: it reaches twoTries (below) with
    // the attempt's diagnostics stashed, never a premature build result.
    stage('Merge + Quality') {
      steps {
        script {
          if (env.PREPARE_FAILED == 'true') {
            echo 'skipped: Prepare failed, nothing to merge'
          } else if (!onlyStages().isEmpty()) {
            echo 'skipped: ONLY_STAGES selects a partial build; the gates read the union of every shard, so a partial build never merges or gates (and never writes a release candidate)'
          } else {
            twoTries('Merge + Quality') {
              checkout scm
              sh 'git clean -ffdxq'
              sh 'ci/jenkins-image.sh'
              def dirs = []
              def passed = 0
              for (int i = 0; i < shardPlan.size(); i++) {
                def id = shardPlan[i].id
                dir("shards/${id}") {
                  try {
                    unstash "shard-${id}"
                  } catch (err) {
                    echo "shard ${id}: no results to unstash (${err.message})"
                  }
                }
                if (fileExists("shards/${id}/ci-results")) {
                  dirs << "shards/${id}/ci-results"
                } else {
                  echo "shard ${id}: no ci-results stashed"
                }
                if (shardResults[id] == 'passed') {
                  passed++
                }
              }
              echo "${passed}/${shardPlan.size()} shards passed"
              // R475: each script's exit is captured WITHOUT setting a build
              // result -- an inner catchError would swallow the failure and
              // mark the build red before twoTries ever saw it. Both scripts
              // run, the attempt's available diagnostics are stashed, and any
              // nonzero exit is then raised as a normal failure so the
              // existing twoTries retries once on another phone. The retry's
              // stash replaces this one's; a failure that persists leaves the
              // build red with the final attempt's diagnostics stashed.
              // Aborts and timeouts still interrupt sh(returnStatus: true)
              // and reach the helper's cause classification unchanged.
              def mergeStatus = sh(script: 'ci/run.sh ci/merge.sh "$DECK_CI_OUT" ' + dirs.join(' '), returnStatus: true)
              if (env.CI_NIGHTLY == 'true') {
                // The three stability runs' logs join the summary (they are
                // not shards and never join the merge args).
                for (int n = 1; n <= 3; n++) {
                  try {
                    unstash "stability-${n}"
                  } catch (err) {
                    echo "stability run ${n}: no logs to unstash (${err.message})"
                  }
                }
                sh 'echo "stability: $(cat "$DECK_CI_OUT"/stability/*/summary.log 2>/dev/null | grep -c "^=== RUN [0-9]*: PASS")/3 passed"'
              }
              if (env.CI_NIGHTLY == 'true') {
                // Nightly vulnerability rescan (R190): drop the cached databases.
                sh "ci/run.sh sh -c 'rm -rf /go-cache/trivy/db /go-cache/trivy/java-db /go-cache/xdg-cache/govulncheck'"
              }
              env.QUALITY_RESULT = 'failing'
              def qualityStatus = sh(script: 'ci/run.sh ci/quality.sh "$DECK_CI_OUT"', returnStatus: true)
              if (qualityStatus == 0) {
                env.QUALITY_RESULT = 'passing'
              }
              stash name: 'merged', includes: 'ci-results/**', allowEmpty: true
              if (mergeStatus != 0 || qualityStatus != 0) {
                error('Merge + Quality scripts failed: ci/merge.sh exited ' + mergeStatus + ', ci/quality.sh exited ' + qualityStatus)
              }
            }
          }
        }
      }
    }
  }

  post {
    always {
      // The controller: a node of its own (no stage relies on another's
      // workspace). It unstashes the merged results and builds the reports.
      // Like every node block it runs through twoTries, whose finally
      // cleans this node's own workspace and its @tmp/@libs siblings (R477).
      script {
        twoTries('reports') {
          checkout scm
          sh 'git clean -ffdxq'
          try {
            unstash 'merged'
          } catch (err) {
            echo "no merged results to unstash (${err.message})"
          }
          // The retried-stages record (R475): stages that passed only on their
          // second try, written for ci/jenkins-report.sh's CI summary section.
          writeFile file: 'ci-results/retried-stages.txt', text: retriedStagesText()
          junit testResults: 'ci-results/junit-merged/*.xml', allowEmptyResults: true,
                skipMarkingBuildUnstable: true, skipPublishingChecks: true
          copyArtifacts projectName: env.JOB_NAME, selector: lastCompleted(), filter: 'allure-history/**',
                        target: 'previous', optional: true, fingerprintArtifacts: false
          // R475: the report command's exit is captured WITHOUT setting a
          // build result -- an inner catchError would swallow the failure
          // and mark the build unstable before twoTries ever saw it. The
          // HTML reports, badges and archives below still run, so the
          // attempt's available diagnostics are retained, and a nonzero
          // exit is then raised as a normal failure so the existing
          // twoTries retries once on another phone. A failure that persists
          // leaves the build red with the final attempt's diagnostics
          // archived. Aborts and timeouts still interrupt
          // sh(returnStatus: true) and reach the helper's cause
          // classification unchanged.
          def reportStatus = sh(script: 'ALLURE_CACHE_DIR="$HOME/.cache/deck-allure" ci/jenkins-report.sh "$DECK_CI_OUT" previous/allure-history', returnStatus: true)
          publishHTML([reportName: 'Allure', reportDir: 'allure-report', reportFiles: 'index.html',
                       keepAll: true, alwaysLinkToLastBuild: true, allowMissing: true])
          publishHTML([reportName: 'CI summary', reportDir: 'ci-summary', reportFiles: 'index.html',
                       keepAll: true, alwaysLinkToLastBuild: true, allowMissing: true])
          script {
            // README badges (public via https://int21h.mooo.com/jenkins-static/
            // deck/ci/<branch>/<id>.svg; "build" is the plugin's own). Declared on
            // every build, so a build without counts shows "not run", not the
            // previous build's numbers.
            def testsBadge = addEmbeddableBadgeConfiguration(id: 'tests', subject: 'tests', status: 'not run', color: 'lightgrey')
            def coverageBadge = addEmbeddableBadgeConfiguration(id: 'coverage', subject: 'coverage', status: 'not run', color: 'lightgrey')
            def qualityBadge = addEmbeddableBadgeConfiguration(id: 'quality', subject: 'quality', status: 'not run', color: 'lightgrey')
            if (env.QUALITY_RESULT) {
              qualityBadge.setStatus(env.QUALITY_RESULT)
              qualityBadge.setColor(env.QUALITY_RESULT == 'passing' ? 'brightgreen' : 'red')
            }
            if (fileExists('ci-summary/counts.txt')) {
              def c = [:]
              readFile('ci-summary/counts.txt').split('\n').each { line ->
                def i = line.indexOf('=')
                if (i > 0) {
                  c[line.substring(0, i)] = line.substring(i + 1).trim()
                }
              }
              if (c.pass) {
                def text = 'Tests: ' + c.pass + ' passed, ' + c.fail + ' failed, ' + c.skip + ' skipped, ' + c.flaky + ' flaky'
                if (c.coverage) {
                  text += '; unit coverage ' + c.coverage
                }
                def ok = c.fail == '0'
                testsBadge.setStatus(ok ? c.pass + ' passed' : c.fail + ' failed')
                testsBadge.setColor(ok ? 'brightgreen' : 'red')
                if (c.coverage) {
                  def pct = c.coverage.replace('%', '').toDouble()
                  coverageBadge.setStatus(c.coverage)
                  coverageBadge.setColor(pct >= 80 ? 'brightgreen' : pct >= 60 ? 'yellow' : 'red')
                }
                addSummary(icon: ok ? 'symbol-checkmark-circle-outline plugin-ionicons-api'
                                    : 'symbol-close-circle-outline plugin-ionicons-api',
                           text: text + ' (<a href="' + env.BUILD_URL + 'Allure/">Allure</a>, ' +
                                 '<a href="' + env.BUILD_URL + 'CI_20summary/">CI summary</a>)')
              }
            }
          }
          // ci-results/stability/**/*.log: ci/stability.sh's per-run go test logs,
          // the only full record of a stability failure (the console has an excerpt).
          archiveArtifacts artifacts: 'ci-results/**/*.txt, ci-results/**/*.xml, ci-results/**/*.out, ci-results/stability/**/*.log, ci-summary/**, allure-history/**',
                           allowEmptyArchive: true
          // The final 'retry record' post node (cleanup, after Telegram)
          // refreshes this summary once every post node has finished: the
          // later post nodes' recoveries are not known yet here.
          stash name: 'ci-summary', includes: 'ci-summary/**', allowEmpty: true
          if (reportStatus != 0) {
            error('reports: ci/jenkins-report.sh exited ' + reportStatus)
          }
        }
      }
    }
    // Only a fully green main build (SUCCESS, not UNSTABLE) is a release
    // candidate; success {} runs after always {}, so the reports cannot turn
    // it unstable afterwards. deck/release copies this file.
    success {
      script {
        // A partial (ONLY_STAGES) build never proves the whole suite, so it
        // is never a release candidate, however green it ends.
        if (env.BRANCH_NAME == 'main' && onlyStages().isEmpty()) {
          twoTries('release candidate') {
            // Prepare captured the sha from its checkout (env.GIT_COMMIT is
            // unset under agent none); never archive a candidate without it.
            if (!(env.DECK_CI_SHA ==~ /^[0-9a-f]{40}$/)) {
              error('release candidate: DECK_CI_SHA is not a full commit sha from the checkout: ' + env.DECK_CI_SHA)
            }
            writeFile file: 'ci-results/release-candidate.json',
                      text: '{"commit": "' + env.DECK_CI_SHA + '", "build_url": "' + env.BUILD_URL +
                            '", "build_number": ' + env.BUILD_NUMBER + '}\n'
            archiveArtifacts artifacts: 'ci-results/release-candidate.json', fingerprint: true
          }
        }
      }
    }
    // Every build posts one Telegram message (R145), with the result,
    // failed stage, commit and test counts. Only a red or aborted main or
    // nightly build makes a sound; everything else arrives silently. cleanup
    // runs after success {}, so the message carries the final result. It
    // needs a node (curl) and a checkout for the commit subject.
    cleanup {
      // ONE script, nested finallys (R475): the retry record's FINAL
      // publication happens after every record that belongs to the build is
      // known -- including the outcome of the publishing nodes themselves.
      // The reports node writes its summary before the later post nodes run,
      // so that summary cannot carry their recoveries. 'retry record' runs
      // after EVERY other node block -- reports, release candidate, Telegram
      // -- rewrites retried-stages.txt, refreshes the summary's Retried
      // stages section, re-stashes and re-archives both; its archive is its
      // LAST step and it never calls publishHTML, so a persistent archive
      // failure cannot publish its own provisional recovery row. 'summary
      // publish' sits in the retry record's finally and publishes AFTER that
      // block settles: it re-renders the record from the settled retriedStages
      // (twoTries has already removed a failed retry's provisional entry),
      // refreshes the stashed summary again and calls publishHTML as its LAST
      // step -- its own recovery reaches the published summary only when the
      // publication itself succeeds. The finallys are what make that true
      // even when Telegram or the retry record fails on BOTH tries: a throw
      // from a separate earlier script block would skip the rest of cleanup
      // and the recoveries would never be published. The failure still
      // propagates after the finallys -- the build goes red.
      script {
        try {
          twoTries('Telegram') {
            try {
              checkout scm
            } catch (err) {
              echo "no checkout for the Telegram message (${err})"
            }
            def watched = env.BRANCH_NAME == 'main' || env.CI_NIGHTLY == 'true'
            notifyTelegram(notifyOn: 'ALL', silent: watched ? null : true,
                           extra: env.CI_NIGHTLY == 'true' ? 'nightly (extended lane)' : null)
          }
        } finally {
          try {
            twoTries('retry record') {
              checkout scm
              sh 'git clean -ffdxq'
              try {
                unstash 'ci-summary'
              } catch (err) {
                echo "no CI summary to refresh (${err.message})"
              }
              writeFile file: 'ci-results/retried-stages.txt', text: retriedStagesText()
              sh 'ci/retried-refresh.sh ci-summary ci-results/retried-stages.txt'
              stash name: 'ci-summary', includes: 'ci-summary/**', allowEmpty: true
              archiveArtifacts artifacts: 'ci-results/retried-stages.txt, ci-summary/**', allowEmptyArchive: true
            }
          } finally {
            twoTries('summary publish') {
              checkout scm
              sh 'git clean -ffdxq'
              try {
                unstash 'ci-summary'
              } catch (err) {
                echo "no CI summary to publish (${err.message})"
              }
              writeFile file: 'ci-results/retried-stages.txt', text: retriedStagesText()
              sh 'ci/retried-refresh.sh ci-summary ci-results/retried-stages.txt'
              publishHTML([reportName: 'CI summary', reportDir: 'ci-summary', reportFiles: 'index.html',
                           keepAll: true, alwaysLinkToLastBuild: true, allowMissing: true])
            }
          }
        }
      }
    }
  }
}

// A node name as a label-expression atom: quoted, with \ and " escaped.
def quotedLabelAtom(String name) {
  return '"' + name.replace('\\', '\\\\').replace('"', '\\"') + '"'
}

// The label a block asks its node with (R478): 'pmos && docker', minus the
// failed node on a second try (exclude, already a quotedLabelAtom), minus
// every phone a sibling stability run has claimed, and minus Prepare's own
// phone -- a stability run never shares its phone with another stability run
// or with Prepare, on the first try, the retry or the retry's plain-label
// fallback (both second-try labels are built here). Every other block asks
// the plain label: R476's IO slots arbitrate their sharing.
def nodeLabel(String name, String exclude) {
  def label = 'pmos && docker'
  if (exclude) {
    label = '(pmos && docker) && !' + exclude
  }
  if (name ==~ /stability run [0-9]+/) {
    for (int i = 0; i < stabilityNodes.size(); i++) {
      label = '(' + label + ') && !' + quotedLabelAtom(stabilityNodes[i])
    }
    if (env.PREPARE_NODE) {
      label = '(' + label + ') && !' + quotedLabelAtom(env.PREPARE_NODE)
    }
  }
  return label
}

// Claim this node for a stability run (R478): true when the phone is this
// run's to keep, false when a sibling run already claimed it or it is
// Prepare's phone (rejected even after allocation, so a label that somehow
// scheduled there still never runs a stability body on it). The check and
// the append are plain Groovy with no pipeline step between them, and
// parallel branches interleave only at step boundaries, so two runs never
// both claim one phone. The claim lasts the build: a finished run's phone is
// never reused by a sibling. Non-stability blocks always claim -- they share
// phones through the IO slots, not through this list.
def claimPhone(String name) {
  if (!(name ==~ /stability run [0-9]+/)) {
    return true
  }
  if (env.PREPARE_NODE && env.NODE_NAME == env.PREPARE_NODE) {
    return false
  }
  if (stabilityNodes.contains(env.NODE_NAME)) {
    return false
  }
  stabilityNodes << env.NODE_NAME
  return true
}

// The words of a comma or space separated parameter, as a List built by
// index. Never call a closure method (findAll, each, collect) on the String[]
// that split() returns: the pipeline's saved state would hold a
// non-serializable array iterator, and a save while it is live fails the
// stage with NotSerializableException.
def splitWords(String v) {
  def parts = v.split(/[\s,]+/) as List
  def words = []
  for (int i = 0; i < parts.size(); i++) {
    if (parts[i]) {
      words << parts[i]
    }
  }
  return words
}

// ONLY_STAGES: the stage names a build is limited to, comma or space
// separated. Each names a shard id, a selection (unit, features), a lane id
// (lint, allure-smoke, stability-1..3, stability) or a group (gate,
// extended). Empty: every stage the build would run anyway.
def onlyStages() {
  return splitWords(params.ONLY_STAGES ?: '')
}

// Whether a stage that answers to `names` (its id, its selection and its
// group) is selected: an empty ONLY_STAGES selects everything.
def stageSelected(List names) {
  def only = onlyStages()
  if (only.isEmpty()) {
    return true
  }
  for (int i = 0; i < names.size(); i++) {
    if (only.contains(names[i])) {
      return true
    }
  }
  return false
}

// A selection naming the extended group or a stability run turns the
// extended lane on for this build, as EXTENDED does.
def onlyStagesNamesExtended() {
  def only = onlyStages()
  for (int i = 0; i < only.size(); i++) {
    if (only[i] == 'extended' || only[i] == 'stability' || only[i] ==~ /stability-[123]/) {
      return true
    }
  }
  return false
}

// Why a map stage does not run in this build ('' when it does): Prepare
// failed, the extended lane is off (a stability run outside nightly/EXTENDED
// and an ONLY_STAGES that names it), or ONLY_STAGES leaves it out. `names`
// are the stage's id, its selection and its group, as stageSelected reads
// them.
def outOfScope(List names, boolean ext) {
  if (env.PREPARE_FAILED == 'true') {
    return 'Prepare failed'
  }
  if (ext && env.CI_NIGHTLY != 'true') {
    return 'the extended lane is off (nightly or EXTENDED)'
  }
  if (!stageSelected(names)) {
    return 'ONLY_STAGES does not select it'
  }
  return ''
}

// A map stage this build does not run: declared all the same, stage() its
// first step as in every running branch, so every build shows the same
// stages in the same order, with a body that only says why it was skipped.
def skippedBranch(String name, String why) {
  return {
    stage(name) {
      echo 'skipped: not in this build\'s scope (' + why + ')'
    }
  }
}

// The checked-in plan's shard ids, read on the controller: readTrusted needs
// no node, so Gate can declare every shard stage even when Prepare failed
// before reading the plan. A line scan, not a regex Matcher: a Matcher is
// not serializable, and the pipeline saves state between CPS steps.
def trustedPlanIds() {
  def text = readTrusted('ci/shard-plan.json')
  def ids = []
  def lines = text.split('\n')
  for (int i = 0; i < lines.size(); i++) {
    def line = lines[i]
    def k = line.indexOf('"id"')
    if (k < 0) {
      continue
    }
    def a = line.indexOf('"', k + 4)
    def b = a < 0 ? -1 : line.indexOf('"', a + 1)
    if (a >= 0 && b > a) {
      ids << line.substring(a + 1, b)
    }
  }
  return ids
}

// An error's first line, at most 200 characters: what the retry echo says
// of the first try.
def firstLine(err) {
  def s = ('' + err).trim()
  def nl = s.indexOf('\n')
  if (nl >= 0) {
    s = s.substring(0, nl)
  }
  return s.size() > 200 ? s.substring(0, 200) + '...' : s
}

// One retry for every node block of the build (R475): a try that acquired a
// node and failed runs the block once more on a DIFFERENT node -- the second
// try's label excludes the first try's node, so one phone with a broken
// network or a lost agent cannot fail the same block twice. A user abort is
// never retried; a timeout (TimeoutStepExecution.ExceededTimeout) and a lost
// agent (ExecutorStepExecution.RemovedNodeCause) are, because Jenkins raises
// FlowInterruptedException for all three and only the cause tells them
// apart -- read sandbox-safe through getMessage(), never getCauses(). The
// first error line is recorded BEFORE the abort decision, so an interrupted
// first try still carries its error into the retried-stages record. A first
// try that never acquired a node fails without a second try: a label nothing
// can schedule does not change by asking again.
//
// The block's own bound (blockBoundMinutes) lives HERE and applies to each
// try separately -- no stage timeout encloses the helper, so nothing outside
// can interrupt the retry before its own windows are spent. The second try's
// wait for a node has its OWN deadline: a queue-deadline branch races the
// node ask (parallel, failFast), its timeout wrapping only the wait for the
// acquired flag, never the node step or the body. So RETRY_AGENT_MINUTES (20) bounds
// the queue wait alone, independent of the execution bound the body keeps
// once a node is acquired. If the exclusion label cannot be scheduled in
// that window the helper falls back once to the plain label; if that cannot
// be scheduled either it fails naming the stage and both labels -- no
// second-try node wait is unbounded. The acquired flag tells a schedule
// timeout (never got a node) from a body that ran past the bound.
//
// The second try's stash replaces the first's under the same name, so Merge +
// Quality reads the last try's results. A stage that passes only on its second
// try is recorded (stage, failed node, passed node, first error line) in
// retriedStages, echoed to the console and added to the build page. The record
// is appended WHEN the second try acquires its node, BEFORE its body runs, and
// removed again if that try fails or is aborted: a node that writes the
// record (reports, and the final 'retry record' / 'summary publish' post
// nodes) then sees its OWN recovery while its body runs, and a failed retry
// never leaves a false recovery behind. The build stays green.
def twoTries(String name, Closure body) {
  def attempt = 0
  def failedNode = ''
  def firstError = ''
  def bound = blockBoundMinutes(name)
  retry(count: 2) {
    attempt++
    if (attempt > 1 && !failedNode) {
      error(name + ': its first try never acquired a node, so no second try (' + firstError + ')')
    }
    def passedNode = ''
    if (attempt == 1) {
      try {
        timeout(time: bound, unit: 'MINUTES') {
          // R478: a stability run keeps asking until it lands on a phone no
          // sibling run has claimed and not Prepare's (the ask excludes every
          // claimed phone and Prepare's); every other block claims its node
          // at once.
          def claimed = false
          while (!claimed) {
            node(nodeLabel(name, '')) {
              if (claimPhone(name)) {
                claimed = true
                failedNode = env.NODE_NAME
                try {
                  ioExclusion(name) { body() }
                } finally {
                  cleanWorkspace(name)
                }
              } else {
                echo 'deck stability: ' + name + ' landed on ' + env.NODE_NAME + ', already claimed by a sibling run or left to Prepare; asking for another phone'
              }
            }
          }
        }
      } catch (err) {
        // Record the first error BEFORE the abort decision: a lost agent
        // raises an interruption too, and its retry record must carry it.
        firstError = firstLine(err)
        if (isUserAbort(err)) {
          throw err
        }
        echo 'deck retry: ' + name + ' failed on ' + (failedNode ?: 'no node') + ' (' + firstError + ')'
        if (err instanceof org.jenkinsci.plugins.workflow.steps.FlowInterruptedException) {
          // An interruption (a timeout or a lost agent), not a script
          // failure: retry() lets interruptions through, so raise a normal
          // failure to earn the second try.
          error(name + ': its first try was interrupted (' + firstError + ')')
        }
        throw err
      }
    } else {
      // Second try: the exclusion label first, then the plain label once.
      // The queue-deadline branch bounds the WAIT for a node alone; the ask
      // branch keeps the block's own execution bound inside the node.
      def labels = [nodeLabel(name, quotedLabelAtom(failedNode)), nodeLabel(name, '')]
      def done = false
      def recovery = null
      for (int li = 0; li < labels.size() && !done; li++) {
        def label = labels[li]
        def acquired = false
        try {
          parallel(
            failFast: true,
            'node-ask': {
              // R478: the same claim as the first try -- a stability retry
              // that lands on a sibling's claimed phone or Prepare's releases
              // it and re-asks with fresh exclusions, inside the same queue
              // window.
              def claimed = false
              while (!claimed) {
                node(label) {
                  if (claimPhone(name)) {
                    claimed = true
                    acquired = true
                    passedNode = env.NODE_NAME
                    // Record the recovery BEFORE the body: a node that writes
                    // the record (reports, retry record, summary publish) must
                    // see its own recovery in
                    // retriedStagesText() while its body runs. The catch below
                    // removes it again if this try fails -- only a try that
                    // passes is a recovery.
                    recovery = [stage: name, failedNode: failedNode, passedNode: passedNode, firstError: firstError]
                    retriedStages << recovery
                    try {
                      timeout(time: bound, unit: 'MINUTES') {
                        ioExclusion(name) { body() }
                      }
                    } finally {
                      cleanWorkspace(name)
                    }
                  } else {
                    echo 'deck stability: ' + name + ' landed on ' + env.NODE_NAME + ', already claimed by a sibling run or left to Prepare; asking for another phone'
                  }
                }
                if (!claimed) {
                  label = nodeLabel(name, li == 0 ? quotedLabelAtom(failedNode) : '')
                }
              }
            },
            'queue-deadline': {
              timeout(time: RETRY_AGENT_MINUTES, unit: 'MINUTES') {
                while (!acquired) {
                  sleep(time: 1, unit: 'SECONDS')
                }
              }
            }
          )
          done = true
        } catch (err) {
          if (recovery != null) {
            // This try failed or was aborted: not a recovery. Remove its
            // provisional record (by content -- stage names are unique per
            // build, and parallel branches only ever append).
            for (int ri = 0; ri < retriedStages.size(); ri++) {
              if (retriedStages[ri] == recovery) {
                retriedStages.remove(ri)
                break
              }
            }
            recovery = null
          }
          if (isUserAbort(err)) {
            throw err
          }
          if (acquired || !isTimeoutInterruption(err)) {
            // The body itself failed (or ran past the bound): no third try.
            throw err
          }
          if (li + 1 < labels.size()) {
            echo 'deck retry: ' + name + ' could not schedule ' + label + ' within ' + RETRY_AGENT_MINUTES + ' min; falling back to ' + labels[li + 1]
          } else {
            error(name + ': no agent could be scheduled for the second try within ' + RETRY_AGENT_MINUTES + ' min on either ' + labels[0] + ' or ' + labels[1])
          }
        }
      }
      echo 'deck retry: ' + name + ' passed on its second try on ' + passedNode + ' after failing on ' + failedNode
      addSummary(icon: 'symbol-warning-outline plugin-ionicons-api',
                 text: 'Retried: ' + name + ' failed on ' + failedNode + ', passed on ' + passedNode + ' (' + firstError + ')')
    }
  }
}

// The block's own bound in minutes, by the name twoTries is called with:
// twoTries applies it to EACH try (the first try's node ask and body, the
// second try's body once a node is acquired), and the second try's queue
// wait adds RETRY_AGENT_MINUTES on top through its own deadline -- a retry
// never shrinks the body's own bound, and no outer stage timeout cuts it
// short (TestJenkinsfileStageBounds).
def blockBoundMinutes(String name) {
  if (name ==~ /stability run [0-9]+/) {
    return 120
  }
  if (name == 'Allure smoke') {
    return 15
  }
  return 30
}

// How many of its node's IO slots a stage holds (R476): both for the
// exclusive class (the plan's features-NN shards and the stability runs), one
// for the shared class (the plan's unit-NN shards, Lint and Allure smoke),
// none for every other block (Prepare, Merge + Quality, reports, release
// candidate, Telegram, retry record). The name is the one twoTries is called with.
def ioSlotCount(String name) {
  if (name ==~ /features-[0-9]+/ || name ==~ /stability run [0-9]+/) {
    return IO_SLOTS
  }
  if (name ==~ /unit-[0-9]+/ || name == 'Lint' || name == 'Allure smoke') {
    return 1
  }
  return 0
}

// Wrap a node block's body in its per-node IO lock (R476), taken inside the
// node where NODE_NAME and EXECUTOR_NUMBER are set. The slots are ephemeral
// lockable resources deck-io-<NODE_NAME>-0/-1, one set per node, never
// build-wide, so builds and jobs alike see them. An exclusive stage locks
// slot 0 plus every other slot through `extra` in ONE lock step; a shared
// stage locks the single slot its executor names (EXECUTOR_NUMBER modulo the
// slot count), so two shared stages on one phone take different slots and
// still share it, while an exclusive stage never shares its phone.
def ioExclusion(String name, Closure body) {
  def slots = ioSlotCount(name)
  if (slots <= 0) {
    body()
    return
  }
  def slot = 'deck-io-' + env.NODE_NAME + '-'
  if (slots >= IO_SLOTS) {
    def rest = []
    for (int i = 1; i < IO_SLOTS; i++) {
      rest << [resource: slot + i]
    }
    lock(resource: slot + 0, extra: rest) {
      body()
    }
  } else {
    lock(resource: slot + (((env.EXECUTOR_NUMBER ?: '0') as int) % IO_SLOTS)) {
      body()
    }
  }
}

// R477 (deck-37): leave no workspace behind, without touching another
// block's. Called in `finally` inside both twoTries node bodies, so it runs
// on pass, failure and abort alike, after the body's own finally has
// stashed/archived everything the merge and the reports read. It deletes
// ONLY this block's own allocation: $WORKSPACE is exactly the workspace
// Jenkins leased to this node block (the base name, or @2/@3 when a
// concurrent block on the same agent holds the base), so a block whose own
// lease is @2 already has it in $WORKSPACE and cleans it there. The @libs
// sibling goes first through one sh step; the workspace itself and its @tmp
// sibling then go through deleteDir() file operations, AFTER that step has
// completed: the durable-task controller fails any running sh step whose
// workspace directory disappears mid-step ("missing workspace"), so no
// shell step ever deletes the workspace it is running in. It NEVER deletes
// $WORKSPACE@2 or $WORKSPACE@2@tmp: on a shared agent that sibling is
// ANOTHER concurrent node block's live workspace (build #187: unit-03's
// cleanup removed features-03's deck_ci_main@2 mid-run, destroying its test
// results and durable-task state). The per-agent caches are never touched:
// deck-go-cache-jenkins is a Docker volume and ~/.cache/deck-allure lives in
// the agent's home, both outside every path below. A cleanup that cannot
// finish (an abort interrupts even this step) says so and never fails the
// build.
def cleanWorkspace(String name) {
  try {
    sh 'rm -rf "$WORKSPACE@libs"'
    deleteDir()
    dir(env.WORKSPACE + '@tmp') {
      deleteDir()
    }
    echo 'deck cleanup: removed ' + env.WORKSPACE + ' and its @tmp/@libs siblings'
  } catch (err) {
    try {
      echo 'deck cleanup: ' + name + ' could not clean its workspace (' + firstLine(err) + '); the build is not failed'
    } catch (ignored) {
      // An abort interrupts even the echo; the cleanup still never fails
      // the build.
    }
  }
}

// Whether an interruption carries a cause the retry policy treats as
// retryable: a step timeout (TimeoutStepExecution.ExceededTimeout, "Timeout
// has been exceeded"), a lost agent (ExecutorStepExecution.RemovedNodeCause,
// "Agent was removed") or its wait-timeout sibling ("Timeout waiting for
// agent to come back"). getCauses() is NOT whitelisted in the default Groovy
// sandbox (RejectedAccessException), but Throwable.getMessage is -- and
// FlowInterruptedException overrides getMessage() to join its causes' short
// descriptions, so the cause is read through the message. Those three
// descriptions are fixed strings in the workflow plugins; a user abort
// (CauseOfInterruption.UserInterruption, "Aborted by ...") carries none.
def retryableInterruption(err) {
  if (!(err instanceof org.jenkinsci.plugins.workflow.steps.FlowInterruptedException)) {
    return false
  }
  def msg = err.getMessage() ?: ''
  return msg.contains('Timeout has been exceeded') ||
         msg.contains('Agent was removed') ||
         msg.contains('Timeout waiting for agent to come back')
}

// Whether an interruption is a step timeout (ExceededTimeout cause) rather
// than a user abort or a lost agent: only a schedule timeout falls back to
// the plain label on the second try.
def isTimeoutInterruption(err) {
  if (!(err instanceof org.jenkinsci.plugins.workflow.steps.FlowInterruptedException)) {
    return false
  }
  return (err.getMessage() ?: '').contains('Timeout has been exceeded')
}

// A user abort (a FlowInterruptedException with no retryable cause): it
// passes through unretried.
def isUserAbort(err) {
  return (err instanceof org.jenkinsci.plugins.workflow.steps.FlowInterruptedException) && !retryableInterruption(err)
}

// The retried-stages record as tab-separated lines (stage, failed node,
// passed node, first error line) for ci/jenkins-report.sh's CI summary.
def retriedStagesText() {
  def lines = []
  for (int i = 0; i < retriedStages.size(); i++) {
    def r = retriedStages[i]
    lines << r.stage + '\t' + r.failedNode + '\t' + r.passedNode + '\t' + r.firstError
  }
  return lines.isEmpty() ? '' : lines.join('\n') + '\n'
}

// One plan shard: its own node (through twoTries), checkout, clean workspace,
// CI image and its ci/suite.sh selection, its results stashed in `finally`
// whether it passed or failed. stage() is the closure's first step, before
// catchError and before the node ask, so the stage view keeps the map's order.
def shardBranch(Map shard) {
  return {
    stage(shard.id) {
      catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
        twoTries(shard.id) {
          try {
            checkout scm
            sh 'git clean -ffdxq'
            sh 'ci/jenkins-image.sh'
            withEnv(shardSelection(shard)) {
              sh 'ci/run.sh ci/suite.sh'
            }
            shardResults[shard.id] = 'passed'
          } finally {
            stash name: "shard-${shard.id}", includes: 'ci-results/**', allowEmpty: true
          }
        }
      }
    }
  }
}

// The shard's ci/suite.sh selection (R472): a unit shard runs its packages
// and skips the features pass; a features shard runs its files (paths are
// godog's, relative to features/) and skips the unit pass.
def shardSelection(Map shard) {
  if (shard.kind == 'unit') {
    return ['DECK_CI_GO_PACKAGES=' + shard.members.join(' '), 'DECK_CI_FEATURES_PATHS=none']
  }
  def paths = []
  for (int i = 0; i < shard.members.size(); i++) {
    paths << shard.members[i].replaceFirst(/^features\//, '')
  }
  return ['DECK_CI_GO_PACKAGES=none', 'DECK_CI_FEATURES_PATHS=' + paths.join(',')]
}

// The Lint lane: gofmt -l, go vet, go mod tidy drift, golangci-lint, on its
// own node like every other branch. A red lint fails the build, and the
// merged quality gate re-runs the same golangci invocation (ci/quality.json).
def lintBranch() {
  return {
    stage('Lint') {
      catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
        twoTries('Lint') {
          checkout scm
          sh 'git clean -ffdxq'
          sh 'ci/jenkins-image.sh'
          sh 'ci/run.sh ci/lint.sh'
        }
      }
    }
  }
}

// The Allure smoke lane: the pinned Allure CLI still renders the Godog
// formatter's output (R196). Its own node, checkout and image like every
// other branch; the fixture runs in the image, the CLI on the agent's JRE.
def allureSmokeBranch() {
  return {
    stage('Allure smoke') {
      catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
        twoTries('Allure smoke') {
          checkout scm
          sh 'git clean -ffdxq'
          sh 'ci/jenkins-image.sh'
          sh '''
            mkdir -p allure-smoke/fixture/allure-results
            DECK_ALLURE_FIXTURE_OUT=/w/allure-smoke/fixture/allure-results \
              ci/run.sh go test -count=1 -run '^TestAllureFormatterWritesResultsForAFixtureRun$' ./features/
            ALLURE_CACHE_DIR="$HOME/.cache/deck-allure" ci/allure-smoke.sh allure-smoke/fixture allure-smoke/report
          '''
        }
      }
    }
  }
}

// Nightly only: three clean-state runs (R145), the map's FIRST entries
// (R478: at the head, no dependency on the gate) -- declared on every
// build, skipped with a reason when the extended lane is off or
// ONLY_STAGES leaves it out -- each on its own node (never Prepare's, and
// never a sibling run's: twoTries claims each run's phone for the build,
// R478) with its own checkout, clean and image, stashing ci-results/stability/ back
// in `finally`. Merge + Quality unstashes all three and prints `N/3
// passed`; the CI summary lists the three verdicts and one `stability:
// N/3 passed` line from the same logs; a failed run makes the build red.
// Each is `ci/stability.sh 1` on the agent itself (not in ci/run.sh: the
// script starts its own ci/run.sh siblings).
def stabilityRunBranch(int run) {
  return {
    stage("Stability run ${run}") {
      catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
        twoTries("stability run ${run}") {
          try {
            checkout scm
            sh 'git clean -ffdxq'
            sh 'ci/jenkins-image.sh'
            stabilityRun(run)
          } finally {
            stash name: "stability-${run}", includes: 'ci-results/stability/**', allowEmpty: true
          }
        }
      }
    }
  }
}

// One clean-state ci/stability.sh run, numbered n in its log and summary
// (DECK_STABILITY_FIRST_RUN), into $DECK_CI_OUT/stability/ on this node.
def stabilityRun(int n) {
  sh """
    mkdir -p "\$DECK_CI_OUT/stability"
    echo "stability run ${n} on \$NODE_NAME"
    DECK_STABILITY_FIRST_RUN=${n} TMPDIR="\$PWD/\$DECK_CI_OUT/stability" ci/stability.sh 1
  """
}