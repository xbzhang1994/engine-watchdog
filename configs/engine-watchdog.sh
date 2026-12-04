#!/bin/sh
# engine-watchdog 控制脚本
#
# 非 systemd 场景:  start | stop | restart | status | check
# systemd 场景:    install | uninstall
#                  install 会按当前目录生成 /etc/systemd/system 下的服务文件,
#                  并完成 daemon-reload + enable + start,不需要手工复制或改路径。
#
# 说明: 停止看门狗不会停止被守护的引擎(除非用 systemctl 且 KillMode 不是 process)。

set -u

DIR=$(cd "$(dirname "$0")" && pwd)
BIN="$DIR/engine-watchdog"
CONFIG="$DIR/config.json"
SETTINGS="$DIR/settings.json"
PIDFILE="$DIR/engine-watchdog.pid"
CONSOLE="$DIR/logs/engine-watchdog-console.log"
UNIT_NAME="engine-watchdog.service"
UNIT_PATH="/etc/systemd/system/$UNIT_NAME"

# settings.json 存在才带 -settings
ARGS="-config $CONFIG"
if [ -f "$SETTINGS" ]; then
  ARGS="$ARGS -settings $SETTINGS"
fi

# 进程是否真的在运行。僵尸进程(Z)也算已退出:容器等环境里父进程可能不回收。
alive() {
  pid=$1
  kill -0 "$pid" 2>/dev/null || return 1
  if [ -r "/proc/$pid/stat" ]; then
    state=$(sed 's/^[^)]*) //' "/proc/$pid/stat" 2>/dev/null | cut -c1)
    [ "$state" = "Z" ] && return 1
  fi
  return 0
}

# 输出正在运行的 pid;未运行返回 1
running_pid() {
  [ -f "$PIDFILE" ] || return 1
  pid=$(cat "$PIDFILE" 2>/dev/null || true)
  [ -n "${pid:-}" ] || return 1
  alive "$pid" || return 1
  echo "$pid"
}

need_root() {
  if [ "$(id -u)" != "0" ]; then
    echo "错误: 该操作需要 root 权限,请用 sudo 执行"
    exit 1
  fi
}

need_systemd() {
  if ! command -v systemctl >/dev/null 2>&1; then
    echo "错误: 本机没有 systemctl,无法使用 systemd。"
    echo "       请改用: $0 start"
    exit 1
  fi
  if [ "$(ps -p 1 -o comm= 2>/dev/null)" != "systemd" ]; then
    echo "错误: 当前环境不是由 systemd 管理(PID 1 不是 systemd),无法安装服务。"
    echo "       请改用: $0 start"
    exit 1
  fi
}

case "${1:-}" in
  start)
    if pid=$(running_pid); then
      echo "已在运行, pid=$pid"
      exit 0
    fi
    [ -x "$BIN" ] || { echo "错误: 找不到可执行文件 $BIN"; exit 1; }
    [ -f "$CONFIG" ] || { echo "错误: 找不到配置文件 $CONFIG"; exit 1; }
    mkdir -p "$DIR/logs"
    nohup "$BIN" $ARGS >>"$CONSOLE" 2>&1 &
    echo $! >"$PIDFILE"
    sleep 1
    if pid=$(running_pid); then
      echo "已启动, pid=$pid"
    else
      echo "错误: 启动失败, 详见 $CONSOLE"
      rm -f "$PIDFILE"
      exit 1
    fi
    ;;

  stop)
    if pid=$(running_pid); then
      kill "$pid" 2>/dev/null
      i=0
      while alive "$pid" && [ "$i" -lt 20 ]; do
        sleep 0.5
        i=$((i + 1))
      done
      if alive "$pid"; then
        kill -9 "$pid" 2>/dev/null
        echo "已强制结束 pid=$pid"
      else
        echo "已停止 pid=$pid"
      fi
    else
      echo "未在运行"
    fi
    rm -f "$PIDFILE"
    ;;

  restart)
    "$0" stop
    sleep 1
    exec "$0" start
    ;;

  status)
    if pid=$(running_pid); then
      echo "运行中, pid=$pid"
    else
      echo "未运行"
      exit 3
    fi
    ;;

  check)
    exec "$BIN" -check $ARGS
    ;;

  install)
    need_root
    need_systemd

    if pid=$(running_pid); then
      echo "错误: 已有进程在运行(pid=$pid),请先执行 $0 stop"
      exit 1
    fi

    UNIT_SRC="$DIR/engine-watchdog.service"
    if [ -f "$UNIT_SRC" ]; then
      # 以包内的服务文件为模板,只把路径改成当前实际目录
      sed -e "s|^WorkingDirectory=.*|WorkingDirectory=$DIR|" \
          -e "s|^ExecStart=.*|ExecStart=$BIN -config $CONFIG|" \
          "$UNIT_SRC" >"$UNIT_PATH"
      echo "已按模板生成服务文件: $UNIT_PATH"
    else
      cat >"$UNIT_PATH" <<EOF
[Unit]
Description=Engine Watchdog
After=network.target

[Service]
Type=simple
User=root
WorkingDirectory=$DIR
ExecStart=$BIN -config $CONFIG
Restart=on-failure
RestartSec=10s
KillMode=process

[Install]
WantedBy=multi-user.target
EOF
      echo "已生成服务文件: $UNIT_PATH"
    fi

    systemctl daemon-reload
    systemctl enable "$UNIT_NAME" >/dev/null 2>&1
    systemctl restart "$UNIT_NAME"
    sleep 1
    if systemctl is-active --quiet "$UNIT_NAME"; then
      echo "已安装并启动: $UNIT_NAME (开机自启已启用)"
      echo "查看状态: systemctl status $UNIT_NAME"
      echo "查看日志: tail -f $DIR/logs/engine-watchdog-\$(date +%Y-%m-%d).log"
    else
      echo "错误: 服务未能启动,请执行 systemctl status $UNIT_NAME 查看原因"
      exit 1
    fi
    ;;

  uninstall)
    need_root
    need_systemd

    systemctl stop "$UNIT_NAME" 2>/dev/null
    systemctl disable "$UNIT_NAME" 2>/dev/null
    rm -f "$UNIT_PATH"
    systemctl daemon-reload
    echo "已卸载 $UNIT_NAME (配置文件和日志保留在 $DIR)"
    ;;

  *)
    echo "用法: $0 {start|stop|restart|status|check|install|uninstall}"
    echo
    echo "  start      启动看门狗(后台,自带 pid 管理)"
    echo "  stop       停止看门狗(不影响被守护的引擎)"
    echo "  restart    重启看门狗"
    echo "  status     查看运行状态"
    echo "  check      只校验配置"
    echo "  install    安装为 systemd 服务并启动(需要 root)"
    echo "  uninstall  卸载 systemd 服务(需要 root)"
    exit 2
    ;;
esac
