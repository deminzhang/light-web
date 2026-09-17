# light-web

局域网媒体库:把资源目录里的文件按 **视频 / 音频 / 图片 / 图书 / 小说 / 应用** 六个模块列成网页,
浏览器直接播放与阅读。另有一份 **密码保护的镜像站点**,放隐私内容。

Go 标准库实现,单文件可执行,零外部运行依赖(只有 `golang.org/x/text` 用于 GBK 文本解码)。

尚未实现的部分(电子表格与更多电子书格式、长页面悬浮跳转等)见 [TODO.md](TODO.md)。

## 资源目录

两个资源根,子目录分法完全一样,模块定义在 `config.json` 里:

```
Data/home/            普通资源(主页 /)
  video/              视频   mp4 mkv rmvb …
  audio/              音频   mp3 flac m4a …
  image/              图片   jpg png webp …
  books/              图书   pdf epub txt docx csv …
  novels/             小说   txt md
  soft/               应用   apk exe zip …

Data/privacy/         隐私资源(镜像主页 /privacy,需密码)
  video/ audio/ image/ books/ novels/ soft/
```

两个根目录都支持任意层级子目录,列表页可按文件夹筛选。

## 运行

```bash
go build -o light-web.exe .
./light-web.exe                    # 默认读同目录 config.json,监听 0.0.0.0:8080
./light-web.exe -addr :9000        # 临时换端口
./light-web.exe -config D:/x.json  # 换配置文件
```

`config.json` 是**本机配置,不入库**;首次运行(或手工删掉后)会照同目录下的模板
`config0.json` 复制一份,模板不在时用内置默认值落盘。启动时自动建好两个资源根及各自的模块子目录。

## 配置

| 字段 | 说明 |
| --- | --- |
| `host` / `port` | 监听地址,默认 `0.0.0.0:8080` |
| `privacy_pass` | 隐私站点密码(模板里默认 `1414`,**请改**) |
| `session_ttl` | 隐私登录有效期(秒),默认 12 小时;会话存在内存里,重启需重新登录 |
| `scan_cache_ttl` | 目录扫描结果缓存(秒),默认 30;上传/重命名/移动会立即刷新缓存 |
| `disable_write` | 置 `true` 关掉上传 / 重命名 / 移动(接口 403,页面上不再出现表单),默认开放 |
| `home_root` / `privacy_root` | 两个资源根,相对路径相对 `config.json` 所在目录解析 |
| `modules[]` | 模块定义:`kind`(URL 段)、`dir`(资源根下的子目录)、`label`(显示名)、`desc`(主页说明)、`exts`(收录的扩展名) |
| `transcode` | 视频按需转码(见下节):`enabled`、`ffmpeg`、`cache`、`hls_time`、`max_jobs`、`args` |

`modules` 留空则用内置默认六模块;只写部分字段的模块,其余按 `kind` 从默认值补齐。

## 路由

| 路径 | 说明 |
| --- | --- |
| `/` | 主页,六个模块卡片 + 各模块文件数与总体积 |
| `/video` `/audio` `/image` `/books` `/novels` `/soft` | 模块列表页,顶部可筛选名称与文件夹 |
| `/video?f=<相对路径>` | 深链:直接载入某个视频/音频 |
| `/novels/read?f=<路径>&c=<章号>`、`/books/read?f=…` | 阅读页(章节目录 + 正文,字号可调) |
| `POST /<kind>/upload` | 上传(multipart:`dir` 目标文件夹 + 多个 `file`) |
| `POST /<kind>/rename` | 重命名(`rel` 原路径 + `name` 新文件名) |
| `POST /<kind>/move` | 移动到本模块子文件夹(`rel` 原路径 + `dir` 目标文件夹,留空=模块根目录) |
| `/media/<模块目录>/<相对路径>` | 原始文件,支持 Range 断点与大文件拖动 |
| `/api/transcode` | 转码能力说明(`enabled` / `exts` / `ffmpeg` / `max_jobs`) |
| `/api/transcode?kind=video&rel=<路径>` | 启动或查询该文件的转码任务,回报 `state` / `segments` / `percent` / `url` |
| `/tc/<key>/index.m3u8`、`/tc/<key>/segNNNNN.ts` | 转码产物(HLS 播放列表与分片);隐私站是 `/privacy/tc/...`,同样要密码 |
| `/privacy`、`/privacy/<kind>`、`/privacy/media/...` | 隐私镜像站,除资源根外与主站完全一致 |
| `/privacy/login`、`/privacy/logout` | 密码登录 / 退出 |

## 写操作(上传 / 重命名 / 移动)

列表页顶部有上传条:左边选目标文件夹(默认跟随当前筛选的文件夹),右边选文件(可多选),
上传到不存在的子文件夹会自动建目录;每个文件行 / 每张缩略图右上角的 `⋯` 里是重命名与移动。
表单是普通 HTML 表单,禁用 JavaScript 也能用。

规则(三种操作共用):

- 目标一律限制在该模块目录之内,`..`、盘符、冒号、隐藏目录(`.`/`$` 开头)全部拒绝;
- 文件名必须是单层名字,不含 `\ / : * ? " < > |` 与控制字符,也不接受隐藏文件与 Office 锁文件;
- 扩展名必须属于该模块(`books` 只收 `pdf doc docx epub txt md csv …`),否则写进去也列不出来;
- 重名不覆盖:目标已存在就报错,原文件原样留着;上传先写 `.part` 再改名,传了一半的文件不会出现在列表;
- 隐私站的写操作与其它页面一样要密码,未登录是 403;主站与隐私站各写各的资源根。
- 关掉写操作:配置里 `"disable_write": true`,接口返回 403 且页面上不再渲染任何表单。

## 各模块的行为

- **视频 / 音频** — 列表点击即载入页首播放器;`mp4/webm/mov` 等浏览器原生格式直接起流,
  `rmvb / mkv / avi / flv / wmv / ts …` 由服务端现转 HLS 后播放(见下节),边转边放。
- **图片** — 图墙 + 灯箱,方向键翻页、`Esc` 关闭。
- **图书** — `pdf` 在站内用内嵌阅读器直接看(不再触发下载),`doc` 借本机 Word 转成文本后按章节读,
  `epub / txt / docx / csv` 在站内转文本阅读(`csv` 出表格);`mobi / azw3 / chm / xls` 等仍是下载。
  每页右上角的 `原文件` 是直达原始文件的退路(浏览器不认 pdf 内嵌时用)。
- **小说** — `txt / md` 按 `第N章/回/卷/节/部` 自动分章,左侧目录、上一章/下一章、字号可调。
- **应用** — 列出 `apk / exe / zip` 等安装包,带大小与日期,点击即下载。

`doc` 的转换走本机 Word(`New-Object -ComObject Word.Application`,只读打开后另存为文本),
需要机器上装了 Office;转换结果按「路径 + 大小 + 修改时间」在内存里缓存,翻章不会反复启动 Word。
没装 Word 的机器(以及非 Windows)会给出提示,页面照常可用,仍可下载原文件。

## 按需转码(浏览器播不了的视频)

`rmvb / mkv / avi / kux / flv / wmv / ts` 这类格式浏览器解不了,服务端用 `ffmpeg` 现转 HLS:
点开列表里的文件后页面轮询 `/api/transcode`,转出第一个分片就开始播,后面边转边放,播放器右侧显示
进度;转完的产物留在磁盘上,再点开同一个文件直接播,不会再启动 ffmpeg。

- **产物缓存**:主站 `tc/<key>/`,隐私站 `tc-privacy/<key>/`(相对 `config.json`)。
  `key` 由「站点 + 模块 + 相对路径 + 文件大小 + 修改时间」算出,文件一改自然重转;
  没有 `#EXT-X-ENDLIST` 的产物视为半成品,下次启动时清掉。
- **并发**:`transcode.max_jobs`(默认 2),超出的请求回报 `busy`;服务退出时会收掉还在跑的 ffmpeg。
- **没装 ffmpeg 不静默失败**:接口与播放器都会给出明确提示,原文件照旧可下载。
- **隐私站的产物**挂在 `/privacy/tc/...` 之下,未登录一律 403,与隐私站的其它内容一视同仁。
- **缓存不会自动清理**(转一部 1.8GB 的电影可能落几百 MB),不需要时直接删掉 `tc/` 与 `tc-privacy/`。
- 前端用 `static/hls.min.js`(hls.js)播 HLS;Safari / iOS 这类原生支持 HLS 的浏览器不经 hls.js。

转码参数在 `config.json` 的 `transcode` 段:

| 字段 | 说明 |
| --- | --- |
| `enabled` | 置 `false` 关掉转码,页面退回"下载后本地看" |
| `ffmpeg` | ffmpeg 可执行文件:绝对路径或 PATH 里的名字;都找不到时再试配置目录及其上一级的 `bin/`(Windows 补 `.exe`) |
| `cache` | 产物缓存目录,相对 `config.json` 解析;隐私站另用 `<cache>-privacy` |
| `hls_time` | 分片时长(秒),默认 6;实际切点还受关键帧间隔限制,想切得更碎就在 `args` 里加 `-g` |
| `max_jobs` | 同时转码数上限,默认 2 |
| `args` | ffmpeg 输出参数,默认 `libx264 -preset veryfast -crf 23 -pix_fmt yuv420p` + `aac 128k` |

## 安全

- 隐私站点整站(页面与媒体文件)都要密码;未登录时页面跳登录页,媒体请求返回 403。
- 登录 cookie 只挂在 `/privacy` 路径下,主站拿不到;密码用常量时间比较,失败会延迟 500ms。
- 媒体路径逐段解析并校验,`..`、盘符、冒号一律拒绝,不会读出资源根以外的文件。
- 写操作(上传 / 重命名 / 移动)复用同一套解析:只能落在模块目录内,文件名只取单层名字,
  重名不覆盖;隐私站的写操作同样要密码。
- 主站本身没有登录,能访问到它就等于能上传与改名;只想给别人看不想让别人写,就把
  `disable_write` 置 `true`。
- 跨站脚本由 `html/template` 自动转义。

## 测试

```bash
go test ./internal/...
```

覆盖:配置默认值与校验、目录扫描/缓存/路径安全、txt-docx-epub-csv 解析与分章、
`doc` 的 Word 转换与缓存、页面路由、Range 直链、越界拦截、隐私站整站鉴权与退出失效、
上传(含越界/扩展名/重名/隐藏目录等拒绝路径)、重命名与移动、`disable_write` 关断、
隐私站写操作鉴权、pdf 内嵌查看、按需转码(能力说明、关断与缺少 ffmpeg 的提示、非法请求、
隐私站产物鉴权与产物名白名单、启动清理半成品、真 RMVB 端到端边转边播与产物复用)。
