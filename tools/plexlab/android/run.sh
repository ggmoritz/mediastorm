#!/bin/bash
# Boots the device $AVD without a window and opens adb on port 5555.
set -euo pipefail
AVD=${AVD:-phone}
# The device trusts only the adb key of its first start, so the key has to
# outlive the container; a new one would lock us out of a signed-in device.
mkdir -p /sdk/adb-home && rm -rf ~/.android && ln -s /sdk/adb-home ~/.android
rm -f "$ANDROID_AVD_HOME/$AVD.avd"/*.lock
adb start-server
emulator -avd "$AVD" -no-window -no-boot-anim -no-snapshot -no-metrics -accel on -gpu swiftshader_indirect -port 5554 ${EMULATOR_ARGS:-} &
E=$!
# Power the device down on "docker stop"; killing it loses unwritten data.
trap 'adb shell reboot -p || true; for _ in $(seq 60); do kill -0 $E 2>/dev/null || exit 0; sleep 1; done; kill $E' TERM INT
adb wait-for-device
until [ "$(adb shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" = 1 ]; do kill -0 $E; sleep 2; done
for s in window_animation_scale transition_animation_scale animator_duration_scale; do adb shell settings put global $s 0; done
echo "BOOTED $AVD"
IP=$(hostname -i | cut -d' ' -f1)
socat "TCP-LISTEN:5555,fork,reuseaddr,bind=$IP" TCP:127.0.0.1:5555 &
wait $E
