# RousiPro 的 IYUU 辅种对接

IYUU 的 `rousi` 记录使用 `sid=82`。旧域名 `rousi.zip` 已停用，旧索引中的种子 ID 可能与 PeerGo 上另一条种子重号。迁移需要更新站点记录、清理旧索引并用 PeerGo 的 ID 和 v1 info hash 重新收录。站点侧无法修改 IYUU 的中央索引。见 [Issue #262](https://github.com/ledccn/iyuuplus-dev/issues/262) 和 [IYUU 站点适配流程](https://doc.iyuu.cn/reference/new_site)。

## 授权收录

在 PeerGo API 进程设置 `PEERGO_IYUU_INDEX_TOKEN`，使用单独生成的至少 32 字节随机值的无填充 base64url 表示。配置留空时不会挂载索引路由。经授权的收录程序只通过 HTTPS 请求，在请求头中使用 `Authorization: Bearer <站点索引密钥>`。该密钥仅能访问下面的两个读取接口。

| 接口 | 内容 |
| --- | --- |
| `GET /api/compat/iyuu/v1/torrents?limit=50` | 按 `changed_at, torrent_id` 排序的已发布种子及曾发布后退回或下架的记录。返回 `items`、`next` 和 `has_more`。 |
| `GET /api/compat/iyuu/v1/torrents/{id}/metainfo?info_hash={hash}` | 该 ID 和 v1 info hash 对应的索引用元数据。返回只包含原始 `info` 字典的 bencode。编号、哈希或可见状态不匹配时返回 404。 |

`available: true` 的记录包含 `torrent_id`、`info_hash` 和 `changed_at`。`available: false` 的记录只用于通知收录方撤下该 ID。索引响应省去站点用户、标题、Tracker 地址与下载凭据。原始 `info` 字节供 IYUU 指纹解码器使用，包含计算所需的文件名、大小和分块等元数据。

首次从空游标开始。后续用上次成功处理完一页的 `next.changed_at` 与 `next.torrent_id` 作为 `after_changed_at` 和 `after_id`，即使 `has_more=false` 也应保留游标用于下次同步。初次迁移需要全量扫描，之后可按游标跟进新种与状态变化。当前公开的 IYUU 爬虫客户端没有提供批量撤下操作，`available: false` 的记录需交由索引维护方处理。

## IYUUPlus 驱动补丁

[iyuuplus-rousi.patch](iyuuplus-rousi.patch) 基于 [IYUUPlus 6610e57](https://github.com/ledccn/iyuuplus-dev/commit/6610e577604eecdd5d6bc15af6c5087045eb800c)。补丁沿用 `rousi` 站点代码，添加个人 API Key 设置，并让自动辅种队列把候选哈希传给 Rousi 驱动。驱动只访问 `https://rousi.pro`，先用个人 API Key 读取详情并比对候选，再获取该用户的短时下载地址。下载的元数据还会重新核对原始 `info` 字节的哈希。支持的是 IYUUPlus 中由 IYUU 匹配生成的自动辅种任务。

实际取种沿用 [PeerGo API v1](API_V1.md)，需要会员本人已授权的 `torrent:read` 与 `torrent:download`。站点索引密钥无法领取带会员 Tracker 凭据的种子。

MoviePilot 的 IYUU 插件会把无占位符的下载模板作为 API 地址，发送 `POST /api/compat/iyuu/v1/enclosure?id={当前种子 ID}`，以 `X-Api-Key` 传自己的 PeerGo 个人 API Key。PeerGo 以 `{"code":0,"message":"success","data":"<短时下载 URL>"}` 返回。既有下载接口仍会检查会员的下载限制与购买状态。见 [MoviePilot IYUU 插件实现](https://github.com/jxxghp/MoviePilot-Plugins/blob/main/plugins.v2/iyuuautoseed/__init__.py)。

### 联调顺序

1. 由 IYUU 维护方确认沿用 `sid=82`，清除旧编号索引和收录端的旧查重缓存。将域名改为 `rousi.pro` 并使用 HTTPS，详情模板改为 `torrents/{}`。新版数据收录核对后，把下载模板切换为 `api/compat/iyuu/v1/enclosure`，模板里无需种子 ID 或 passkey 占位符。
2. 收录方应用驱动补丁，设置 `IYUU_ROUSI_INDEX_TOKEN`，使用已有的 `IYUU_APPID`、`IYUU_SECRET` 和 IYUU 指纹解码器执行 `php webman spider rousi --type=rss`。Rousi 驱动在该模式内读取站点索引，并通过 IYUU 原有流程上报。恢复时可把上一次输出的查询参数传给 `--uri='?after_changed_at=…&after_id=…'`。
3. 用一条迁移种和一条新种核对 IYUU 候选的 `torrent_id` 和 `info_hash`，再各用一名授权会员从 IYUUPlus 与 MoviePilot 取种并完成下载器校验。另用一条已知的旧候选确认哈希不匹配会被拒绝。
