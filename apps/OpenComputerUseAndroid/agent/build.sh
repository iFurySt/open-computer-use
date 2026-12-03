#!/usr/bin/env bash
# Builds ocu-agent.dex.jar from src/ (requires JDK 11+ and Android SDK d8 + android.jar).
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"

if [ -z "${JAVA_HOME:-}" ]; then
  if [ -d "/opt/homebrew/opt/openjdk/libexec/openjdk.jdk/Contents/Home" ]; then
    export JAVA_HOME="/opt/homebrew/opt/openjdk/libexec/openjdk.jdk/Contents/Home"
  elif command -v /usr/libexec/java_home >/dev/null 2>&1; then
    export JAVA_HOME="$(/usr/libexec/java_home)"
  fi
fi
JAVAC="${JAVA_HOME:+$JAVA_HOME/bin/}javac"

SDK="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-/opt/homebrew/share/android-commandlinetools}}"
ANDROID_JAR="$(find "$SDK/platforms" -maxdepth 2 -name 'android.jar' 2>/dev/null | sort -V | tail -n 1)"
D8="${D8_BIN:-$SDK/cmdline-tools/latest/bin/d8}"
if [ ! -x "$D8" ]; then
  D8="$(find "$SDK/build-tools" -maxdepth 2 -name 'd8' 2>/dev/null | sort -V | tail -n 1 || true)"
fi
[ -n "$ANDROID_JAR" ] && [ -f "$ANDROID_JAR" ] || { echo "android.jar not found under $SDK/platforms (set ANDROID_HOME or ANDROID_SDK_ROOT)" >&2; exit 1; }
[ -n "$D8" ] && [ -x "$D8" ] || { echo "d8 not found under $SDK (set ANDROID_HOME or D8_BIN)" >&2; exit 1; }

rm -rf "${HERE:?}/classes"
mkdir -p "$HERE/classes"

JAVA_FILES=()
while IFS= read -r -d '' f; do JAVA_FILES+=("$f"); done < <(find "$HERE/src" -name '*.java' -print0)
"$JAVAC" --release 11 -nowarn -classpath "$ANDROID_JAR" -d "$HERE/classes" "${JAVA_FILES[@]}"

CLASS_FILES=()
while IFS= read -r -d '' f; do CLASS_FILES+=("$f"); done < <(find "$HERE/classes" -name '*.class' -print0)
"$D8" --min-api 30 --lib "$ANDROID_JAR" --output "$HERE/out.zip" "${CLASS_FILES[@]}"

cp "$HERE/out.zip" "$HERE/ocu-agent.dex.jar"
echo "built $HERE/ocu-agent.dex.jar"
