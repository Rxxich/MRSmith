package server

// installScript sets up the agent on a node. The panel puts its own address
// in place of __PANEL__. Usage:
//
//	curl -fsSL https://panel/agent/install.sh | sh -s -- CODE [--observe]
const installScript = `#!/bin/sh
# MRSmith agent: installs /usr/local/bin/mrsmith-agent, joins the panel with
# a one-time code and runs as the systemd service mrsmith-agent.
set -eu

PANEL='__PANEL__'
CODE=""
MODE=manage
MODE_SET=0
FORCE=0

die() { echo "Ошибка: $*" >&2; exit 1; }

for a in "$@"; do
    case "$a" in
        --observe) MODE=observe; MODE_SET=1 ;;
        --manage) MODE=manage; MODE_SET=1 ;;
        --force) FORCE=1 ;;
        -*) die "неизвестный параметр $a" ;;
        *) CODE="$a" ;;
    esac
done

[ "$(id -u)" = 0 ] || die "запустите от root: curl … | sudo sh -s -- КОД"
[ "$(uname -s)" = Linux ] || die "агент работает только на Linux"
command -v systemctl >/dev/null 2>&1 || die "нужен systemd"
command -v curl >/dev/null 2>&1 || die "нужен curl"
command -v sha256sum >/dev/null 2>&1 || die "нужен sha256sum (coreutils)"

case "$(uname -m)" in
    x86_64|amd64) ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    *) die "архитектура $(uname -m) не поддерживается" ;;
esac

CONF=/etc/mrsmith-agent/agent.yaml
if [ -f "$CONF" ] && [ "$FORCE" = 0 ]; then
    ENROLL=0
else
    [ -n "$CODE" ] || die "укажите код подключения из панели"
    ENROLL=1
fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT INT TERM

echo "→ Скачиваю агента (linux-$ARCH)"
curl -fsSL --retry 3 --retry-delay 2 "$PANEL/agent/bin/linux-$ARCH" -o "$TMP/mrsmith-agent" || die "не скачался агент с $PANEL"
curl -fsSL --retry 3 --retry-delay 2 "$PANEL/agent/bin/linux-$ARCH.sha256" -o "$TMP/sum" || die "не скачалась контрольная сумма"
want=$(cut -c1-64 "$TMP/sum")
got=$(sha256sum "$TMP/mrsmith-agent" | cut -c1-64)
[ "$want" = "$got" ] || die "контрольная сумма не сошлась: файл повреждён по дороге"
chmod 755 "$TMP/mrsmith-agent"
VERSION=$("$TMP/mrsmith-agent" version) || die "агент не запускается на этом сервере"

if [ "$ENROLL" = 0 ]; then
    if [ -n "$CODE" ] && ! "$TMP/mrsmith-agent" known >/dev/null 2>&1; then
        echo "Агент здесь уже был, но в панели его ноды больше нет: подключаю заново."
        ENROLL=1
    else
        echo "Агент уже подключён к панели: обновляю программу, подключение остаётся прежним."
    fi
fi

if [ "$ENROLL" = 1 ]; then
    echo "→ Подключаю ноду к панели (режим: $MODE)"
    "$TMP/mrsmith-agent" enroll --panel "$PANEL" --code "$CODE" --mode "$MODE"
elif [ "$MODE_SET" = 1 ]; then
    # The mode is chosen here, on the node: an explicit flag changes it.
    sed -i "s/^mode: .*/mode: $MODE/" "$CONF"
    grep -q "^mode: $MODE\$" "$CONF" || echo "mode: $MODE" >>"$CONF"
    echo "→ Режим агента: $MODE"
fi

if systemctl is-active --quiet mrsmith-agent 2>/dev/null; then
    systemctl stop mrsmith-agent
fi
install -m 755 "$TMP/mrsmith-agent" /usr/local/bin/mrsmith-agent

cat >/etc/systemd/system/mrsmith-agent.service <<'UNIT'
[Unit]
Description=MRSmith agent
Documentation=https://github.com/Rxxich/MRSmith
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/mrsmith-agent run
Restart=always
RestartSec=5
PrivateTmp=yes
ProtectHome=read-only

[Install]
WantedBy=multi-user.target
UNIT

systemctl daemon-reload
systemctl enable mrsmith-agent >/dev/null 2>&1
systemctl restart mrsmith-agent
sleep 2
systemctl is-active --quiet mrsmith-agent || die "служба не запустилась: journalctl -u mrsmith-agent -n 50"
if [ "$ENROLL" = 1 ]; then
    echo "✓ Агент $VERSION работает. Нода появится в панели через несколько секунд."
else
    echo "✓ Агент обновлён до версии $VERSION."
fi
echo "  Журнал: journalctl -u mrsmith-agent -f"
`
