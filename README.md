# VAC 视频压缩管理

手机优先的 Linux / NAS 视频压缩工具。自动发现超过阈值的视频，支持压缩、验收、替换，以及删除并备份原片。支持 Intel QSV、Intel VAAPI 与 CPU。完整设计及限制见 [项目方案](docs/方案.md)。

**访问范围**　VAC 无需登录，打开后直接进入视频库。任何能连接服务的人都可以查看和下载媒体、更改设置，并在文件权限允许时替换、删除或恢复原片。请仅向可信设备开放端口，远程访问时使用带身份验证的反向代理或 VPN，并限制对原始端口的直连。

## GitHub 自动发布

推送到 `dev`、`main` 或 `master` 会将 Linux AMD64 和 ARM64 镜像发布到 `ghcr.io/<所有者>/<仓库名>:<分支名>`。地址使用小写，`main` 和 `master` 同时更新 `latest`。推送 `v0.11.0` 形式的 Git 标签会发布 `v0.11.0` 和 `0.11.0` 两个镜像标签，并创建对应的 GitHub Release。

工作流使用 GitHub 自动提供的 `GITHUB_TOKEN`。仓库需要允许 Actions 写入 Packages 和发布 Release。如果已存在同名包，请检查该包是否授权当前仓库写入。用户能否直接拉取镜像取决于包的可见性。

## 从 [v0.11.0 Release](https://github.com/sundev126/video-auto-compressor/releases/tag/v0.11.0) 部署

Release 提供 Linux AMD64 和 ARM64 独立程序包、Compose 配置包及 `SHA256SUMS`。Docker 镜像仅发布到 GHCR。使用 Compose 部署 `v0.11.0` 时，在独立目录中下载 `vac-v0.11.0-compose.tar.gz` 和 `SHA256SUMS`，然后校验并解压配置包。

```sh
sha256sum --check --ignore-missing SHA256SUMS
tar -xzf vac-v0.11.0-compose.tar.gz
mkdir -p config videos output
cp -n .env.example .env
```

编辑 `.env` 中的用户、用户组和目录，确认 `VAC_IMAGE` 指向该版本。升级已有部署时请手动更新原 `.env` 中的版本号。运行 `docker compose pull` 从 GHCR 拉取镜像，然后选择一种方式启动。

```sh
# CPU
docker compose up -d --no-build --pull never

# Intel GPU，确认宿主机存在 /dev/dri/renderD* 后启动
docker compose -f docker-compose.yml -f docker-compose.intel.yml up -d --no-build --pull never
```

直接在 Linux 运行时，根据架构下载 `vac-v0.11.0-linux-amd64.tar.gz` 或 `vac-v0.11.0-linux-arm64.tar.gz`，解压后运行 `vac`。需自行安装 FFmpeg 和 FFprobe，图片压缩还需 libvips 命令行工具和 ExifTool。可参考下方本地开发命令设置 `VAC_MEDIA`、`VAC_OUTPUT`、`VAC_DATA` 和 `VAC_ADDR`。

## 从源码构建并启动

在项目根目录准备三个独立目录。下面使用当前用户创建目录，已有媒体库请直接在 `.env` 中填写绝对路径。

```sh
mkdir -p config videos output
cp -n .env.example .env
id -u
id -g
```

将 `.env` 中的 `PUID` 和 `PGID` 改为实际有权限的用户与组。配置和输出目录需要可写，替换原片还需要源目录写权限。配置目录放在 NAS 本机磁盘。前端只使用容器内路径。

**无 Intel GPU 或仅使用 CPU**

```sh
docker compose up -d --build
```

**使用 Intel GPU**

确认宿主机存在渲染节点后，使用两份 Compose 文件启动。Intel 配置只映射 `/dev/dri`，镜像自动读取渲染设备的组号。

```sh
ls -l /dev/dri/renderD*
docker compose -f docker-compose.yml -f docker-compose.intel.yml up -d --build
```

**容器权限**

- `PUID` 和 `PGID` 决定 VAC 访问文件时使用的账号和主组，默认各为 1000。管理不同 NAS 用户所拥有的文件时，可以把两项都设为 `0`，让 VAC 以 root 运行。VAC 无登录，所有能连到服务的用户都能执行替换和恢复等操作。使用 root 模式时，请只挂载需要管理的目录，并限制服务的访问范围。
- 启动脚本自动读取渲染组，再按配置以普通账号或 root 启动 VAC。无需手填 `RENDER_GID` 或启用特权模式。启动后在「设置 → 硬件加速」检查 H.264 和 H.265 的试编码结果。
- 自定义 Compose 配置请通过 `environment` 传入 `PUID` 和 `PGID`。若显式指定非 root 的 `user` 或 `--user`，进程会沿用 Docker 分配的用户和组，这时仍需自行授权设备。

如构建环境无法访问默认 Go 模块代理，可在 `.env` 设置可信的 `GOPROXY`，或使用 Docker 的构建代理。首次构建需要下载依赖。

在可信局域网打开 `http://NAS地址:8080` 即可使用。若使用反向代理，请启用 HTTPS 并对 `/api/events` 关闭代理缓冲。

## 首次使用

1. 设置页检查 Intel 编码检测结果、监控及输出目录。默认查找大于 1000 MB 且已稳定 60 秒的视频。测试小样时可临时调低这两个值。
2. 点击视频库的缩略图可预览原片，点击文件信息或勾选框可选择操作对象。浏览器无法直接播放时会尝试兼容播放，也可下载原片。选中后可配置压缩，或点击「删除并备份」。单个视频也可在「文件详情」中删除。
   在压缩设置中，「自动码率」会随分辨率和视频编码重算实际使用的码率和预计体积。「视频码率」使用固定码率，「目标大小」按目标体积反算码率。输出格式和编码设备会在估算卡片实时显示。
3. 在验收页检查画面、声音、音轨、字幕和大小。可下载检查，满意后选择「替换源文件」保留原片备份，或选择「替换并删除源文件」在成片发布后永久删除原片。更换封装会改变扩展名。
   逐条勾选或点击「全选本页」后，可通过「批量操作」替换源文件、替换并删除源文件、保留或删除压缩结果。翻页保留勾选，提交后留在待验收页。
4. 选择「替换源文件」时，原片备份保存在 `/output/.vac-backup`。若将 `./output` 挂载到 `/output`，备份就在宿主机的 `./output/.vac-backup`。在「任务 → 已完成」查看备份路径、恢复原片或清理成片的输出副本。确认「清理备份源文件」可提前删除该条记录的原片备份，清理后无法在 VAC 恢复原片。备份默认保留 7 天。对重要文件请先做独立备份。
5. VAC 在发布成片前复制并核对原片的 UID、GID、权限位和受支持的文件 ACL。容器权限不足或文件系统拒绝复制时，保留原片并在任务日志记录原因。新备份会记录原权限，恢复时重新应用。飞牛 Windows ACL 的实际行为请用目标 NAS 上的普通用户先验证一条视频。
6. 在视频库确认「删除并备份」后，VAC 先将原片备份至 `/output/.vac-backup` 并校验，再从源目录移除。「任务 → 已完成」中的「原片已删除」项目可在备份保留期内恢复。原路径已有文件时停止恢复。只读挂载无法删除或恢复，备份保留期与替换原片共用，默认 7 天。
7. 单个视频的「文件详情」也可选择「直接删除」。确认后直接从源目录移除原片，历史记录显示「已永久删除」。此操作不会写入备份目录，完成后无法在 VAC 恢复。

### 图片压缩

在「图片」页选择静态 JPEG、PNG、WebP 或 iPhone 的 HEIC/HEIF 照片，点击「配置压缩」选择 JPEG 或 PNG，并可设置最长边。JPEG 可调画质，PNG 保留透明区域。压缩副本保留原图中的 GPS、镜头型号、设备型号和拍摄时间等元数据。在「验收」可对比、下载、保留或删除输出，也可单张或批量替换原图。选择「替换源文件」保留备份，可在「任务 → 已完成」恢复原图。选择「替换并删除源文件」会在替换完成后永久删除原图。Docker 镜像包含图片处理依赖。独立运行处理 HEIC/HEIF 需带 HEVC 解码的 libheif 1.18.2 或更新版本，图片缩略图需要带 `libwebp` 编码器的 FFmpeg。

在「任务 → 当前任务」可暂停或继续图片与视频的压缩队列。点击暂停后，已开始的压缩会完成，排队任务等到继续时再启动。暂停状态在重启后保留，替换、删除和恢复任务继续执行。

## 本地开发与测试

需要 Linux、Go 1.26.4 或更高兼容版本、Node.js 24、FFmpeg、FFprobe。图片集成测试还需要 libvips 命令行工具、HEIF 解码器和 ExifTool。先构建前端，再执行 Go 命令，防止内嵌静态文件在编译时变化。

```sh
(cd frontend && npm ci && npm run build)
cd backend
go test -race -tags nomsgpack ./...
go vet -tags nomsgpack ./...
VAC_MEDIA=../videos VAC_OUTPUT=../output VAC_DATA=../config VAC_ADDR=127.0.0.1:8080 go run -tags nomsgpack .
```

前端开发服务器可另开终端在 `frontend` 下运行 `npm run dev`，会代理到本机 8080 端口。只有安装了 FFmpeg 和 FFprobe 才会运行真实编码和扫描测试。

## 容器集成测试

在 Linux 主机上先用 `docker compose build` 构建本地镜像，再运行 `python3 tests/docker_smoke.py`。测试使用容器内的伪终端模拟渲染设备，检查进程身份、附加组和无设备启动。随后使用临时目录和合成视频，通过 HTTP 验证 CPU 编码、视频分段请求、跨文件系统替换、清理副本及原片恢复。无需连接自己的媒体库。
