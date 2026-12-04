# engine-watchdog

轻量级引擎守护工具,自动拉起宕机的服务并支持定时重启。纯 Go 实现,单个二进制文件,无额外依赖。

## 核心功能

1. **端口健康检查与自动拉起**  
   每隔 N 秒检测配置的端口是否监听,连续失败达到阈值后自动执行 stop + start 拉起服务。

2. **Cron 定时重启**  
   按 cron 表达式(标准 5 段格式)定时执行 stop + start,适合需要周期性重启的场景。

3. **两个功能互斥但独立**  
   - 定时重启期间端口检测跳过,避免误判为故障。
   - 端口检测触发的重启进行中,到点的 cron 任务会延后到下个周期。
   - 可以只配置其中一项:port 为 0 就不做健康检查,cron 为空就不做定时重启。

4. **日志管理**  
   - 按天切割主日志,自动清理超过保留期的旧文件。
   - 每次执行 stop/start 命令的输出单独落盘,便于排查启动失败原因。

5. **智能保护**  
   - 时间窗口内重启次数上限:防止启动脚本有问题时无限重启。
   - 指数退避:拉起失败后等待一段时间(30s→1m→2m→...→5m)再重试。
   - 窗口过期自动恢复:达到上限后不会永久放弃,等窗口滑过后重新尝试。

## 快速开始

### 1. 获取

**方式 A:下载已编译的版本(推荐)**

从 [Releases](https://github.com/xbzhang1994/engine-watchdog/releases) 下载对应架构的压缩包:
`engine-watchdog-<版本>-linux-amd64.tar.gz` 或 `engine-watchdog-<版本>-linux-arm64.tar.gz`。

解压后得到:

- `engine-watchdog` (Linux amd64 或 arm64)
- `config.json` / `settings.json` (已是可用配置,直接改即可)
- `engine-watchdog.sh` (控制脚本)
- `engine-watchdog.service` (systemd 服务模板)

解压后先赋可执行权限:

```bash
chmod +x engine-watchdog engine-watchdog.sh
```

**方式 B:自己编译**

需要 Go 1.19+:

```bash
git clone git@github.com:xbzhang1994/engine-watchdog.git
cd engine-watchdog
bash build.sh v1.0.0
```

产物是两个可直接部署的目录:`dist/engine-watchdog-linux-amd64/` 和 `dist/engine-watchdog-linux-arm64/`。

### 2. 配置

直接编辑 `config.json`,至少包含一个引擎:

```json
{
  "engines": [
    {
      "name": "my-service",
      "port": 8080,
      "cron": "0 4 * * *",
      "stop": "systemctl stop my-service || true",
      "start": "systemctl start my-service"
    }
  ]
}
```

**字段说明:**

- `name`: 引擎名称,必填,仅限字母数字和 `._-`,会出现在日志文件名中。
- `port`: 健康检查的端口,0 或不配置表示不做端口检测。
- `cron`: 定时重启的 cron 表达式(5 段: `分 时 日 月 周`),空字符串或不配置表示不做定时重启。
- `stop`: 停止命令,可选;拉起前先执行,失败不阻止后续启动。
- `start`: 启动命令,必填。
- `start_delay`: 启动后等待多少秒再检测端口。不配置则使用全局 `default_start_delay`；显式设为 `0` 表示关闭延迟，立即检测；正数表示具体等待秒数。必须小于 `start_timeout`。

**进阶配置 (`settings.json`,可选):**

在 `config.json` 同目录下创建 `settings.json` 可覆盖全局参数,不存在则使用默认值:

```json
{
  "log_dir": "logs",
  "log_level": "info",
  "log_max_days": 30,
  "interval": "10s",
  "fail_threshold": 3,
  "start_timeout": "5m",
  "stop_timeout": "30s",
  "restart_window": "10m",
  "max_restarts": 5,
  "default_start_delay": 5
}
```

**参数说明:**

- `log_dir`: 日志目录(相对路径以 config.json 所在目录为基准)。
- `log_level`: 日志等级,可选 `debug` / `info` / `warn` / `error`。
- `log_max_days`: 日志保留天数,超期文件自动删除。
- `interval`: 端口检测间隔。
- `fail_threshold`: 连续失败多少次判定宕机并重启。
- `start_timeout`: 执行 start 后等待端口就绪的超时时间。
- `stop_timeout`: stop 命令的最长执行时间。
- `restart_window`: 统计重启次数的时间窗口。
- `max_restarts`: 窗口内允许的最大自动重启次数。
- `default_start_delay`: 启动命令执行后等待多少秒再检测端口，默认 5 秒。避免启动脚本返回过快导致端口误判。

### 3. 运行

```bash
# 控制脚本(最简单)
./engine-watchdog.sh start      # 启动
./engine-watchdog.sh status     # 查看状态
./engine-watchdog.sh restart    # 重启看门狗(不影响引擎)
./engine-watchdog.sh stop       # 停止看门狗(不影响引擎)
./engine-watchdog.sh check      # 只校验配置

# 一条命令安装为 systemd 服务(自动写 unit、daemon-reload、开机自启、启动)
sudo ./engine-watchdog.sh install
sudo ./engine-watchdog.sh uninstall   # 卸载服务

# 前台运行(调试用)
./engine-watchdog -config config.json
```

`install` 会按实际安装目录生成 `/etc/systemd/system/engine-watchdog.service`，不需要手工复制或修改 `ExecStart` 路径。

**systemd 服务模板(`engine-watchdog.service`):**

```ini
[Unit]
Description=Engine Watchdog
After=network.target

[Service]
Type=simple
User=root
WorkingDirectory=/opt/engine-watchdog
ExecStart=/opt/engine-watchdog/engine-watchdog -config /opt/engine-watchdog/config.json
Restart=on-failure
RestartSec=10s
KillMode=process

[Install]
WantedBy=multi-user.target
```

**重要:** `KillMode=process` 不要删。systemd 默认的 `control-group` 在 `systemctl stop` 时会终止该服务 cgroup 内的所有进程,连带杀掉看门狗启动的引擎;`process` 只杀看门狗主进程,引擎继续运行。

### 4. 查看日志

```bash
# 主日志(看门狗自己的运行日志)
tail -f logs/engine-watchdog-$(date +%Y-%m-%d).log

# 命令输出(某次启动失败时的详细输出)
ls -lt logs/cmd-*.log | head -5
cat logs/cmd-my-service-start-20261203-120000.log
```

## 命令行参数

```bash
./engine-watchdog -h
```

- `-config string`: 引擎配置文件路径,默认 `config.json`。
- `-settings string`: 全局参数文件路径,默认在 config.json 同目录下找 `settings.json`。
- `-check`: 只校验配置,不启动。
- `-version`: 打印版本后退出。

## 配置验证

```bash
./engine-watchdog -check -config config.json
```

严格解析:出现未知字段(例如拼错的键名、旧版的 `fail-threshold`)会直接报错,避免"配置写错了却静默按默认值运行"。

## 注意事项

1. **start/stop 命令建议先手动加载环境变量**  
   systemd 启动的服务拿到的是最小环境,不会加载 `/etc/profile`,`JAVA_HOME`、`PATH` 等可能缺失,
   导致 `start.sh` 找不到 java 或依赖库而启动失败。推荐写法:

   ```json
   "stop":  "source /etc/profile && cd /opt/your-app/bin && /bin/bash start.sh stop || true",
   "start": "source /etc/profile && cd /opt/your-app/bin && /bin/bash start.sh daemon"
   ```

   要点:`source /etc/profile` 加载环境变量;先 `cd` 到脚本目录;用 `/bin/bash` 显式调用脚本。
   如果目标机器没有 bash 只有 `sh`(dash),把 `source` 换成 `.`(英文句点)。

2. **启动命令必须后台化或快速退出**  
   看门狗不会等待 start 命令执行完毕,而是立即开始轮询端口。如果 start 是常驻前台的命令(例如直接运行 `java -jar xxx.jar`),
   应改为后台启动(加 `&`)或使用 systemd/supervisor 托管。

3. **stop 命令建议容错**  
   引擎已经不在时 stop 通常会失败,建议在命令末尾加 `|| true` 避免看门狗误判为停止失败。

4. **端口绑定地址不影响检测**  
   看门狗通过读取 `/proc/net/tcp` 判断端口状态,无论服务绑定 `0.0.0.0`、`127.0.0.1` 还是具体 IP 都能识别。

5. **Cron 使用本机时区**  
   定时任务按看门狗运行时的系统时区执行。容器环境若无 TZ 数据可能退化为 UTC。

6. **看门狗自身退出不带引擎,但 systemd 停服务可能连带杀掉引擎**  
   直接结束看门狗进程(`kill`、前台运行时 `Ctrl+C`)时,引擎继续运行:引擎由 `setsid` 启动,不在看门狗的进程组里。  
   但用 `systemctl stop engine-watchdog` 时,杀哪些进程由 systemd 的 `KillMode` 决定:默认 `control-group` 会终止该服务 cgroup 内的所有进程(引擎也在其中),只有 `KillMode=process` 才只杀看门狗主进程。所以 systemd 托管时不要删掉 service 文件里的 `KillMode=process`(见上文 systemd 示例)。

## 常见问题

**Q: 为什么端口一直检测失败?**

检查:
1. 服务是否真的在监听该端口:`ss -lntp | grep :端口`。
2. start 命令能否手动执行成功。
3. start 命令的输出日志(`logs/cmd-引擎名-start-*.log`)里有无报错。

**Q: 自动拉起达到上限后不再重试?**

等待重启窗口滑过。例如窗口是 10 分钟、上限是 5 次,连续 5 次拉起失败后会暂停,
但 10 分钟后最早的一次重启时间点移出窗口,允许重试次数恢复到 4,看门狗会再次尝试。

**Q: 如何只做定时重启,不做健康检查?**

把 `port` 设为 0 或省略该字段。

**Q: 如何只做健康检查,不做定时重启?**

把 `cron` 设为空字符串或省略该字段。

**Q: 定时重启期间服务宕机会触发自动拉起吗?**

不会。正在执行定时重启时端口检测会跳过,不计入失败次数。重启完成后会继续正常检测。

## 构建

需要 Go 1.19+:

```bash
# 本地构建
go build -o engine-watchdog ./cmd/engine-watchdog

# 交叉编译 Linux
GOOS=linux GOARCH=amd64 go build -o engine-watchdog-linux-amd64 ./cmd/engine-watchdog
GOOS=linux GOARCH=arm64 go build -o engine-watchdog-linux-arm64 ./cmd/engine-watchdog

# 使用构建脚本
./build.sh v1.0.0
```

## 开发

```bash
# 运行测试
go test ./...

# 代码检查
go vet ./...

# 格式化
go fmt ./...
```

## 许可

MIT
