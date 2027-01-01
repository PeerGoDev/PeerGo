# MoviePilot 的 Rousi Pro 辅种

站点需先部署支持 [批量反查](API_V1.md#按-v1-info_hash-批量反查种子) 的 Core API。此功能使用现有数据库和个人 API Key，无需单独索引服务或数据库迁移。部署时同步更新站点实际使用的 Nginx 或 OpenResty 配置，避免把下载器的哈希列表和短时下载链接记录到访问日志。

## 安装与配置

1. 使用带 PeerGo 兼容补丁的 Rousi Pro 辅种插件。原版 v1.0.0 的 MoviePilot 下载器适配器没有导出原种，直接命中的同哈希任务又会被跳过。要跨站补种，需要同时更新插件和服务端。
2. 在 Rousi Pro 的「账户设置 → API Key」创建个人密钥，勾选 `profile:read`、`torrent:read` 和 `torrent:download`。将密钥填入 MoviePilot 对应站点的 API Key 栏，或在插件设置里填写。无需购买权限。
3. 选中存有已完成任务的目标下载器。首次试跑时把每小时上限设为 1，关闭「跳过校验」与「校验失败降级为跳过校验重试」。确保原任务的保存路径和文件名没有变动，原始文件仍然完整。
4. 保存并在插件页运行「重新检测」及「立即辅种一轮」。在下载器检查新增任务的保存目录、校验进度和 `Rousi Pro辅种` 标签。确认能校验至 100% 并做种后，再按需开启定时任务。

### 下载器要求

- **qBittorrent** 推荐使用支持导出原种的版本（4.5 及以上）。插件通过 MoviePilot 已配置的实例调用导出接口，无需另填下载器账号。当 MoviePilot 强制自动管理而原任务使用手动路径时，插件会跳过该任务以避免保存目录改变。
- **Transmission 和无法导出的 qBittorrent** 需要把原种目录只读挂载到 MoviePilot 容器，并将该容器的环境变量 `ROUSI_TORRENT_DIR` 设为挂载后的目录。支持 `<完整的40位哈希>.torrent` 和 `<名称>.<哈希前16位>.torrent`。插件只读目录的第一层，使用完整的原种哈希再次核对文件。勿公开该目录，原种可能含个人 Tracker 凭据。

例如，给已有的 MoviePilot Compose 服务合并以下设置，左侧路径替换为宿主机实际存放原种的目录。

```yaml
environment:
  ROUSI_TORRENT_DIR: /rousi-torrents
volumes:
  - /path/to/transmission/torrents:/rousi-torrents:ro
```

## 匹配范围与排查

v1 info_hash 对应种子的整个 `info` 字典。同一下载器中已有相同哈希时，插件会跳过重复任务。对未命中的任务，插件在本地尝试移除 `info.source` 或将它设为 `[https://rousi.pro] Rousi Pro`，按重新计算的候选哈希查站。每轮每台下载器最多导出 400 个未命中任务，余下任务会轮转到后续批次。查询只提交哈希，原种和其他站点的 Tracker 地址留在本地。

命中后，插件使用当前数字 ID 读取详情，通过 `data.download_url` 获取个人种子，核对目标哈希后加回原下载器。即使文件名和大小相同，分块、目录结构、其他元数据或来源标记不同仍可能导致无法命中。纯 v2 种子不参与本次反查。

失败队列只保留下载器、任务标识和来源哈希。下轮重试重新核对来源和下载权限。升级后首次运行会清理旧版队列中缓存的个人种子文件，仍在下载器中的原任务会随正常扫描重新匹配。

| 现象 | 处理方法 |
| --- | --- |
| 返回 `400 contract_validation_failed` | 核对站点是否已更新 Core API，并检查代理是否将 `/api/v1/torrents/hashes` 转发到该实例。 |
| `matched` 大于零但 `added` 为零 | 检查所有已配置下载器是否已存在目标哈希，以及是否达到每小时上限。匹配数包含已存在的同哈希任务。 |
| 未命中 | 检查能否导出原种、只读目录与文件名是否正确，以及站内种子是否已公开且当前账户有权读取。未购买的付费种子会被过滤。 |
| HTTP 401、403 或 429 | 分别检查密钥是否有效、授权范围和账户权限、是否应等待下一分钟再试。 |

## 应用插件补丁

配套补丁 [rousicrossseed.patch](rousicrossseed.patch) 基于 [上游 v1.0.0 的源码](https://github.com/fandongfox/moviepilot-plugin-rousi/tree/363d17b883c8216e315b85cf8f5ddf949bd01d12)。在该版本的插件仓库根目录执行下面两条命令。已经解压兼容版安装包的用户可以直接使用包内的 `plugins.v2/rousicrossseed` 目录。

```bash
git apply --check /path/to/PeerGo/docs/integrations/rousicrossseed.patch
git apply /path/to/PeerGo/docs/integrations/rousicrossseed.patch
```

使用标准 MoviePilot Docker 目录布局时，先备份已有插件，再在解压目录或应用补丁后的插件仓库根目录执行以下操作。把 `moviepilot` 换成实际容器名称，重启会短暂中断 MoviePilot 服务。

```bash
docker cp plugins.v2/rousicrossseed moviepilot:/app/app/plugins/
docker restart moviepilot
```

在插件管理中启用「Rousi Pro 辅种」，确认版本显示为 `1.0.1`。这是本次兼容包的版本号。容器重建或插件市场更新可能覆盖手动安装的文件。

开发者可以在装有 `fast-bencode==1.1.8` 的 Python 3.14 环境运行 `python test_crossseed.py`。测试使用构造的种子和模拟的下载器与站点响应，不需要真实密钥。
