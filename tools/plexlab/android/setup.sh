#!/bin/bash
# Downloads the SDK from Google and creates the devices. Safe to repeat.
set -euo pipefail
PHONE="system-images;android-34;google_apis_playstore;x86_64"
TV="system-images;android-36;google-tv;x86_64"
if [ ! -x /sdk/cmdline-tools/latest/bin/sdkmanager ]; then
  mkdir -p /sdk/cmdline-tools /tmp/t && cd /tmp/t
  curl -fsSLo t.zip "https://dl.google.com/android/repository/commandlinetools-linux-${CMDLINE_TOOLS}_latest.zip"
  unzip -q t.zip && rm -rf /sdk/cmdline-tools/latest && mv cmdline-tools /sdk/cmdline-tools/latest
fi
yes | sdkmanager --licenses >/dev/null || true
sdkmanager "platform-tools" "emulator" "$PHONE" "$TV" | grep -v '^\[' || true
mkdir -p "$ANDROID_AVD_HOME"
make() { # name image device ram
  avdmanager list avd -c | grep -qx "$1" && return
  echo no | avdmanager create avd -n "$1" -k "$2" -d "$3"
  cat >> "$ANDROID_AVD_HOME/$1.avd/config.ini" <<C
hw.ramSize=$4
hw.keyboard=yes
disk.dataPartition.size=6G
hw.gpu.enabled=yes
hw.gpu.mode=swiftshader_indirect
C
}
make phone "$PHONE" pixel_6 3072
make tv "$TV" tv_1080p 2048
avdmanager list avd -c
