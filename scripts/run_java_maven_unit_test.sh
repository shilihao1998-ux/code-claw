#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -lt 4 ]; then
  echo "usage: $0 <project_path> <test_class> <test_method> <module>" >&2
  exit 2
fi

PROJECT_PATH="$1"
TEST_CLASS="$2"
TEST_METHOD="$3"
MODULE="$4"

: "${JAVA_HOME:?JAVA_HOME is required. Configure java.home in config/app.json or export JAVA_HOME.}"
: "${MAVEN_SETTINGS_PATH:=/tmp/local-maven-settings.xml}"
: "${HARNESS_LOG_ROOT:=}"
export JAVA_HOME
export PATH="$JAVA_HOME/bin:$PATH"

bash "$(dirname "$0")/ensure_local_maven_settings.sh"

cd "$PROJECT_PATH"
: "${MVN_CMD:=mvn}"

PROJECT_NAME="$(basename "$PROJECT_PATH")"
MODULE_NAME="$(basename "$MODULE")"
APP_LOG_NAME="$PROJECT_NAME"
if [ -n "$MODULE_NAME" ] && [ "$MODULE_NAME" != "." ]; then
  if [[ "$MODULE_NAME" == "$PROJECT_NAME"* ]]; then
    APP_LOG_NAME="$MODULE_NAME"
  else
    APP_LOG_NAME="${PROJECT_NAME}-${MODULE_NAME}"
  fi
fi
LOGBACK_LOG=""
if [ -n "$HARNESS_LOG_ROOT" ]; then
  LOGBACK_LOG="${HARNESS_LOG_ROOT}/${APP_LOG_NAME}/logback.log"
fi
LOGBACK_START_LINE=0
if [ -n "$LOGBACK_LOG" ] && [ -f "$LOGBACK_LOG" ]; then
  LOGBACK_START_LINE=$(wc -l < "$LOGBACK_LOG" | tr -d ' ')
fi

RAW_LOG=$(mktemp)
LOGBACK_DELTA_LOG=$(mktemp)
set +e
"$MVN_CMD" test \
  -Dtest="${TEST_CLASS}#${TEST_METHOD}" \
  -pl "${MODULE}" \
  -am \
  -s "$MAVEN_SETTINGS_PATH" \
  -DfailIfNoTests=false > "$RAW_LOG" 2>&1
MVN_EXIT=$?
set -e

if [ -n "$LOGBACK_LOG" ] && [ -f "$LOGBACK_LOG" ]; then
  LOGBACK_CURRENT_LINE=$(wc -l < "$LOGBACK_LOG" | tr -d ' ')
  if [ "$LOGBACK_CURRENT_LINE" -gt "$LOGBACK_START_LINE" ]; then
    sed -n "$((LOGBACK_START_LINE + 1)),\$p" "$LOGBACK_LOG" > "$LOGBACK_DELTA_LOG"
  fi
fi

echo "========== Test Summary =========="
grep -Eh "Tests run:|BUILD SUCCESS|BUILD FAILURE|Total time:|Finished at:" "$RAW_LOG" | sort -u || true

REACTOR_SUMMARY=$(sed -n '/^Reactor Summary/,$p' "$RAW_LOG" | sed -n '/^Reactor Summary/,/^BUILD /p')
if [ -n "$REACTOR_SUMMARY" ]; then
  echo
  echo "========== Reactor Summary =========="
  echo "$REACTOR_SUMMARY"
fi

if [ "$MVN_EXIT" -ne 0 ]; then
  echo
  echo "========== Failure Key Lines =========="
  grep -Eh "COMPILATION ERROR|There are test failures|Failed tests:|Failures:|Errors:|Caused by:|Exception|ERROR|FAILURE" "$RAW_LOG" \
    | grep -Ev "zss-worker|ShutdownHook|destroy|Socket closed|tellShutdown|DynamicLettuceConnectionFactory|DUBBO.*offline|was destroying" \
    | grep -Ev "DefaultModuleContext|DefaultTransportManager|ChannelManager|/data/applogs/cat/|Load registry store file" \
    | grep -Ev "AbstractDirtiesContextTestExecutionListener|DependencyInjectionTestExecutionListener" \
    | tail -120 || true
fi

if [ -s "$LOGBACK_DELTA_LOG" ]; then
  RUNTIME_KEY_LOGS=$(grep -Eh "TEST_HARNESS_AGENT_INTERFACE_RESULT=|TEST_HARNESS_AGENT_DB_VERIFY_RESULT=|GO_TINY_CLAW_INTERFACE_RESULT=|\"status\":false|status=false|BUILD FAILURE|ERROR|Exception|Caused by:|BusinessException|IllegalArgumentException|NullPointerException|AssertionError" "$LOGBACK_DELTA_LOG" \
    | grep -Ev "zss-worker|ShutdownHook|destroy|Socket closed|tellShutdown|DynamicLettuceConnectionFactory|DUBBO.*offline|was destroying" \
    | grep -Ev "DefaultModuleContext|DefaultTransportManager|ChannelManager|/data/applogs/cat/|Load registry store file" \
    | grep -Ev "ZookeeperRegistry|Notify urls|consumer://|dubbo://|empty://|registry.backup|registry.subscribe" \
    | grep -Ev "AbstractDirtiesContextTestExecutionListener|DependencyInjectionTestExecutionListener" \
    | tail -80 || true)
  if [ -n "$RUNTIME_KEY_LOGS" ]; then
    echo
    echo "========== Runtime Key Logs (Logback: $LOGBACK_LOG) =========="
    echo "$RUNTIME_KEY_LOGS"
  fi
fi

RESULT_MARKERS=$(find "$PROJECT_PATH" -path "*/target/surefire-reports/*" -type f -print0 2>/dev/null \
  | xargs -0 grep -Eh "TEST_HARNESS_AGENT_INTERFACE_RESULT=|TEST_HARNESS_AGENT_DB_VERIFY_RESULT=|GO_TINY_CLAW_INTERFACE_RESULT=" 2>/dev/null \
  | sort -u || true)
if [ -n "$RESULT_MARKERS" ]; then
  echo
  echo "========== Result Markers (Surefire Reports) =========="
  echo "$RESULT_MARKERS"
fi

if [ -n "$LOGBACK_LOG" ] && [ -f "$LOGBACK_LOG" ]; then
  LOGBACK_MARKERS=$(grep -Eh "TEST_HARNESS_AGENT_INTERFACE_RESULT=|TEST_HARNESS_AGENT_DB_VERIFY_RESULT=|GO_TINY_CLAW_INTERFACE_RESULT=" "$LOGBACK_DELTA_LOG" \
    | sort -u || true)

  if [ -n "$LOGBACK_MARKERS" ]; then
    echo
    echo "========== Result Markers (Logback: $LOGBACK_LOG) =========="
    echo "$LOGBACK_MARKERS"
  fi
elif [ -n "$LOGBACK_LOG" ]; then
  echo
  echo "========== Result Markers (Logback) =========="
  echo "未找到日志文件: $LOGBACK_LOG"
fi

rm -f "$RAW_LOG" "$LOGBACK_DELTA_LOG"
exit $MVN_EXIT
