#!/bin/sh
# Runs as root inside the build VM. Installs a pinned agy (Antigravity CLI) for linux-arm64.
# Source: the same GCS tarball the Homebrew cask uses (Casks/a/antigravity-cli.rb), sha256-checked.
set -eu
AGY_VERSION="${AGY_VERSION:-1.5.32-6473668667244544}"          # cask "1.5.32,6473668667244544" with , -> -
AGY_SHA256="${AGY_SHA256:-81645d3773b58e47a172b714110cc86ac98ff3533d60bd6169b736234817fa32}"
URL="https://storage.googleapis.com/antigravity-public/antigravity-cli/${AGY_VERSION}/linux-arm/cli_linux_arm64.tar.gz"
tmp=$(mktemp -d)
curl -fsSL "$URL" -o "$tmp/agy.tgz"
echo "$AGY_SHA256  $tmp/agy.tgz" | sha256sum -c -
mkdir -p /opt/agy
tar -xzf "$tmp/agy.tgz" -C /opt/agy
rm -rf "$tmp"
chmod 755 /opt/agy/antigravity
# Wrapper like the cask's: auto-update off (the version is pinned by the template hash).
cat > /usr/local/bin/agy <<'W'
#!/bin/sh
AGY_CLI_DISABLE_AUTO_UPDATE=true exec /opt/agy/antigravity "$@"
W
chmod 755 /usr/local/bin/agy
su - agent -c 'agy --version'
rm -rf /home/agent/.gemini /root/.gemini
echo "agy=$(agy --version 2>/dev/null)" >> /etc/agentyard-template
cat /etc/agentyard-template
