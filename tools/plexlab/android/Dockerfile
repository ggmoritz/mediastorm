# Android emulator for driving the official Plex apps. The SDK, the system
# images and the devices (with their sign-ins) live in a volume, not here.
FROM eclipse-temurin:17-jre-noble
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates curl unzip socat procps \
    libgl1 libpulse0 libnss3 libnspr4 libxcursor1 libxcomposite1 libxdamage1 libxi6 libxtst6 \
    libxkbcommon0 libxkbfile1 libasound2t64 libx11-xcb1 libxcb-cursor0 libdbus-1-3 libfontconfig1 libglib2.0-0t64 libdrm2 libxrandr2 \
  && rm -rf /var/lib/apt/lists/*
ENV ANDROID_HOME=/sdk ANDROID_SDK_ROOT=/sdk ANDROID_AVD_HOME=/sdk/avd \
    PATH=/sdk/cmdline-tools/latest/bin:/sdk/platform-tools:/sdk/emulator:/opt/java/openjdk/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
ENV CMDLINE_TOOLS=17093898
COPY setup.sh run.sh /usr/local/bin/
RUN chmod +x /usr/local/bin/setup.sh /usr/local/bin/run.sh
CMD ["run.sh"]
