#!/bin/sh
# Builds ocu-agent.dex from src/ (needs Homebrew openjdk and the SDK's cmdline-tools d8 and platforms;android-35).
set -e
HERE="$(cd "$(dirname "$0")" && pwd)"
export JAVA_HOME=/opt/homebrew/opt/openjdk/libexec/openjdk.jdk/Contents/Home
SDK=/opt/homebrew/share/android-commandlinetools
rm -rf "${HERE:?}/classes"; mkdir -p "$HERE/classes"
"$JAVA_HOME/bin/javac" --release 11 -nowarn -classpath "$SDK/platforms/android-35/android.jar" -d "$HERE/classes" $(find "$HERE/src" -name '*.java')
"$SDK/cmdline-tools/latest/bin/d8" --min-api 30 --lib "$SDK/platforms/android-35/android.jar" --output "$HERE/out.zip" $(find "$HERE/classes" -name '*.class')
cp "$HERE/out.zip" "$HERE/ocu-agent.dex.jar"
echo built "$HERE/ocu-agent.dex.jar"
