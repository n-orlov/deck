// deck CI on the homelab Jenkins: multibranch job deck/ci (see docs/ci.md).
//
// agent none: Prepare on one phone reads ci/shard-plan.json and builds the CI
// image, then ONE parallel map fans the suite out into the plan's unit-NN and
// features-NN shards beside the Lint and Allure smoke lanes (and, nightly,
// three Stability runs), each branch on its own node with its own checkout,
// clean, image build and result stash. Merge + Quality unstashes every
// shard's results, unions them with ci/merge.sh and gates the union with
// ci/quality.sh, so the build finishes near its slowest shard plus a short
// merge instead of the summed sequential suite.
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
// node is never retried.
//
// Telegram: notifyTelegram from the homelab shared library
// (github.com/n-orlov/jenkins-library), last, in post { cleanup }.
@Library('homelab') _

import groovy.transform.Field

// The plan Prepare read, and each shard's verdict, shared between Prepare,
// the parallel map and Merge + Quality. @Field so the branch factories below
// see them (a script-level def would be local to run()).
@Field def shardPlan = []
@Field def shardResults = [:]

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
      options { timeout(time: 30, unit: 'MINUTES') }
      steps {
        catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
          script {
            twoTries('Prepare') {
              def scmVars = checkout scm
              // The workspace persists between builds: start from the checkout alone.
              sh 'git clean -ffdxq'
              def nightly = params.EXTENDED || !currentBuild.getBuildCauses('hudson.triggers.TimerTrigger$TimerTriggerCause').isEmpty()
              env.CI_NIGHTLY = nightly ? 'true' : 'false'
              // Pipeline-global: every shard's ci/run.sh ci/suite.sh inherits it.
              env.DECK_CI_GO_EXTRA_FLAGS = nightly ? '-race' : ''
              // `agent none` leaves env.GIT_COMMIT unset: the checkout's
              // return map on this node is where the built sha comes from.
              env.DECK_CI_SHA = scmVars.GIT_COMMIT
              if (nightly) {
                currentBuild.description = 'extended (-race, stability)'
              }
              sh 'ci/jenkins-image.sh'
              // The plan is data: one branch per shard it names, never a
              // hand-written stage list. -print emits id/kind/members TSV (the
              // CI image carries no JSON parser); a bad line fails Prepare.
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
            }
          }
        }
        script {
          env.PREPARE_FAILED = currentBuild.currentResult == 'FAILURE' ? 'true' : 'false'
        }
      }
    }

    // ONE parallel map: every plan shard plus the fixed lanes, all started
    // together. Each branch is self-contained (shardBranch/lintBranch/
    // allureSmokeBranch/stabilityBranch below).
    stage('Gate') {
      steps {
        script {
          if (env.PREPARE_FAILED == 'true') {
            echo 'Prepare failed: no shard or lane runs'
          } else {
            def branches = [:]
            for (int i = 0; i < shardPlan.size(); i++) {
              branches[shardPlan[i].id] = shardBranch(shardPlan[i])
            }
            branches['Lint'] = lintBranch()
            branches['Allure smoke'] = allureSmokeBranch()
            if (env.CI_NIGHTLY == 'true') {
              branches['Stability'] = stabilityBranch()
            }
            parallel branches
          }
        }
      }
    }

    // The union, and the gates on it: unstash every shard's results into its
    // own directory, merge them into the whole-suite artifact set, print the
    // shard verdict count and gate the merged profile. A shard that never
    // stashed contributes nothing and its packages fail the coverage gate.
    stage('Merge + Quality') {
      options { timeout(time: 30, unit: 'MINUTES') }
      steps {
        script {
          twoTries('Merge + Quality') {
            checkout scm
            sh 'git clean -ffdxq'
            sh 'ci/jenkins-image.sh'
            if (env.PREPARE_FAILED == 'true') {
              echo 'Prepare failed: nothing to merge'
            } else {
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
              catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
                sh 'ci/run.sh ci/merge.sh "$DECK_CI_OUT" ' + dirs.join(' ')
              }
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
              catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
                script {
                  env.QUALITY_RESULT = 'failing'
                  sh 'ci/run.sh ci/quality.sh "$DECK_CI_OUT"'
                  env.QUALITY_RESULT = 'passing'
                }
              }
              stash name: 'merged', includes: 'ci-results/**', allowEmpty: true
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
      script {
        twoTries('reports') {
          checkout scm
          sh 'git clean -ffdxq'
          try {
            unstash 'merged'
          } catch (err) {
            echo "no merged results to unstash (${err.message})"
          }
          junit testResults: 'ci-results/junit-merged/*.xml', allowEmptyResults: true,
                skipMarkingBuildUnstable: true, skipPublishingChecks: true
          copyArtifacts projectName: env.JOB_NAME, selector: lastCompleted(), filter: 'allure-history/**',
                        target: 'previous', optional: true, fingerprintArtifacts: false
          catchError(buildResult: 'UNSTABLE', stageResult: 'FAILURE') {
            sh 'ALLURE_CACHE_DIR="$HOME/.cache/deck-allure" ci/jenkins-report.sh "$DECK_CI_OUT" previous/allure-history'
          }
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
        }
      }
    }
    // Only a fully green main build (SUCCESS, not UNSTABLE) is a release
    // candidate; success {} runs after always {}, so the reports cannot turn
    // it unstable afterwards. deck/release copies this file.
    success {
      script {
        if (env.BRANCH_NAME == 'main') {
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
      script {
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
      }
    }
  }
}

// A node name as a label-expression atom: quoted, with \ and " escaped.
def quotedLabelAtom(String name) {
  return '"' + name.replace('\\', '\\\\').replace('"', '\\"') + '"'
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
// network or a lost agent cannot fail the same block twice. An abort is
// never retried (retry() lets it through), and a first try that never
// acquired a node fails without a second try: a label nothing can schedule
// does not change by asking again. The second try's stash replaces the
// first's under the same name, so Merge + Quality reads the last try's
// results, and a successful retry is echoed to the console.
def twoTries(String name, Closure body) {
  def attempt = 0
  def failedNode = ''
  def firstError = ''
  retry(count: 2) {
    attempt++
    if (attempt > 1 && !failedNode) {
      error(name + ': its first try never acquired a node, so no second try (' + firstError + ')')
    }
    def label = attempt == 1 ? 'pmos && docker' : '(pmos && docker) && !' + quotedLabelAtom(failedNode)
    def passedNode = ''
    try {
      node(label) {
        if (attempt == 1) {
          failedNode = env.NODE_NAME
        } else {
          passedNode = env.NODE_NAME
        }
        body()
      }
    } catch (err) {
      if (attempt == 1) {
        firstError = firstLine(err)
        echo 'deck retry: ' + name + ' failed on ' + (failedNode ?: 'no node') + ' (' + firstError + ')'
      }
      throw err
    }
    if (attempt > 1) {
      echo 'deck retry: ' + name + ' passed on its second try on ' + passedNode + ' after failing on ' + failedNode
    }
  }
}

// One plan shard: its own node (through twoTries), checkout, clean workspace,
// CI image and its ci/suite.sh selection, its results stashed in `finally`
// whether it passed or failed. stage() is the closure's first step, before
// catchError and before the node ask, so the stage view keeps the map's order.
def shardBranch(Map shard) {
  return {
    stage(shard.id) {
      catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
        timeout(time: 30, unit: 'MINUTES') {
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
        timeout(time: 30, unit: 'MINUTES') {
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
}

// The Allure smoke lane: the pinned Allure CLI still renders the Godog
// formatter's output (R196). Its own node, checkout and image like every
// other branch; the fixture runs in the image, the CLI on the agent's JRE.
def allureSmokeBranch() {
  return {
    stage('Allure smoke') {
      catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
        timeout(time: 15, unit: 'MINUTES') {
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
}

// Nightly only: three clean-state runs (R145), each on its own node with its
// own checkout, clean and image, each stashing ci-results/stability/ back in
// `finally`. Merge + Quality unstashes all three and prints `N/3 passed`; a
// failed run makes the build red. Each is `ci/stability.sh 1` on the agent
// itself (not in ci/run.sh: the script starts its own ci/run.sh siblings).
def stabilityBranch() {
  return {
    stage('Stability') {
      catchError(buildResult: 'FAILURE', stageResult: 'FAILURE') {
        timeout(time: 120, unit: 'MINUTES') {
          script {
            def runs = [:]
            for (int n = 1; n <= 3; n++) {
              final int run = n
              runs["run ${run}".toString()] = {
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
            parallel runs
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