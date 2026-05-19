#!/usr/bin/env bash
set -euo pipefail

SETTINGS_PATH="${MAVEN_SETTINGS_PATH:-/tmp/local-maven-settings.xml}"
LOCAL_REPOSITORY="${MAVEN_LOCAL_REPOSITORY:-$HOME/.m2/repository}"
OFFLINE="${MAVEN_OFFLINE:-false}"

cat >"$SETTINGS_PATH" <<EOF
<settings xmlns="http://maven.apache.org/SETTINGS/1.2.0"
          xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
          xsi:schemaLocation="http://maven.apache.org/SETTINGS/1.2.0 https://maven.apache.org/xsd/settings-1.2.0.xsd">
  <localRepository>${LOCAL_REPOSITORY}</localRepository>
  <offline>${OFFLINE}</offline>
</settings>
EOF
