---
title: 服务
description: 覆盖了哪些 Cloudflare 服务，各在哪个包里，客户端和界面能做什么。
group: 概览
order: 2
---

下面每个包的路径都是 `github.com/nsgo-dev/nsgo-cloudflare/services/<包名>`，都有 `Client` 和 `View`。应用只会链接它导入的服务。哪些操作仍要去 Cloudflare 控制台，见[限制](limits.md#留给-cloudflare-控制台的操作)。

## 账户的服务

它们按这个顺序排在控制台的侧边栏里，包名也就是它在那里的 ID。

| 分组 | 包 | 内容 |
| --- | --- | --- |
| | `home` | 账户概览：最近 24 小时 Workers 和网站的请求与错误、未激活的网站、失去连接的隧道、最近一次部署失败的项目，每一项都能打开对应的页面 |
| 域名 | `zones` | 网站：状态、计划及其他计划的价格、流量及其主要的国家和地区、状态码、路径、主机名、浏览器与内容类型、来访的 AI 爬虫、缓存、SSL/TLS（含 HSTS、边缘证书与自有证书，以及在你的设备上生成的源站证书和客户端证书）、安全设置、速度与网络设置（含 WordPress 的 Automatic Platform Optimization）、页面的速度测试及得分变化、服务器的健康检查 |
| | `registrar` | 在 Cloudflare 注册的域名：到期时间、自动续费、转移锁、联系人；查找并注册其他域名 |
| | `webanalytics` | Web Analytics：站点及其代码、规则、访问次数、页面浏览量、热门页面、国家和地区、来源网站、浏览器、核心网页指标 |
| 计算 | `workers` | 脚本、版本及其网址、上传版本而不部署、渐进部署与回滚、预览及其部署、绑定、变量与机密、导入 `.env`、运行时设置、定时触发及其运行记录、域名与路由、账户的 workers.dev 名称、用 Access 要求登录、一天、一周或 30 天的指标及运行结果、账户请求数与每日免费上限的对照、实时日志与已存储的日志、日志与跟踪的记录设置及其导出目标、Tail Worker 和 Workers Logpush、Workers for Platforms 的调度命名空间及其脚本、Workers Builds 的构建及其日志、设置和变量，编辑并发布单个模块的代码，连同静态资源发布代码 |
| | `durableobjects` | 命名空间、对象、SQL 控制台、导出、指标 |
| | `workflows` | 工作流与各版本的步骤、实例的每一步与批量操作、保留时间、事件、指标 |
| | `containers` | 容器应用及其健康状况和运行中的实例数，各应用的实例、版本与发布，实例上限，Cloudflare 镜像仓库里的镜像 |
| | `pages` | 项目、部署及其构建日志与 Functions 实时日志、上传文件夹部署、域名、变量、Functions 的绑定与运行时、构建与 Git 设置 |
| | `queues` | 队列、消费者、消息、事件订阅、指标 |
| | `k2` | K2 流：谁可以写入、记录保留时长、订阅及各自落后多少 |
| | `flagship` | Flagship：应用及其功能开关、启用和停用、变体、带百分比的定向规则、试算某个用户得到的值、历史 |
| | `browser` | Browser Run：账户的浏览器会话及关闭会话，把网页变成截图、PDF、Markdown、HTML 或链接列表，抓取整个网站及其进度和页面 |
| 存储 | `r2` | 存储桶、对象浏览、上传文件和整个文件夹、公开链接与临时链接、S3 API 的访问密钥、公开访问、CORS、生命周期与锁定规则、发往队列的事件通知、Basin Catalog 及其命名空间与表、用 Super Slurper 和 Sippy 从其他存储迁入对象、指标 |
| | `d1` | 数据库、表与列、行的浏览与筛选、SQL 控制台、指标、开销最大的语句与推荐的索引、SQL 文件的导入与导出、迁移、时间回溯、只读副本、在 7 天内恢复已删除的数据库 |
| | `kv` | 命名空间、键与值、指标，以 `wrangler kv bulk put` 的 JSON 格式导入和导出 |
| | `hyperdrive` | 数据库配置：连接、TLS（可上传证书）、缓存 |
| | `vectorize` | 索引、向量、查询、元数据索引 |
| | `analyticsengine` | Workers Analytics Engine 的数据集，对其数据点运行 SQL，附有示例，结果可存为 CSV |
| | `pipelines` | 流水线及其 SQL，流水线读取的流，以及写入的接收器：R2 存储桶或 Basin Catalog 的表 |
| | `secretsstore` | Workers 和其他服务共用的密钥：哪些服务可以使用、更换值、复制 |
| AI | `workersai` | 模型目录与试用：聊天（支持视觉的模型可以附上图片）、生成图片、就图片提问和在图中查找物体、文字转语音和语音转文字、翻译、分类和嵌入 |
| | `aigateway` | 网关、其设置（如护栏和重试）、其提供商密钥、自定义提供商、其动态路由及各个版本、其日志（包括保存在 Workers Logs 中的日志；其他日志可以删除，也可以评价其中的回答），以及请求数、token、费用、错误和缓存率 |
| | `aisearch` | 从存储桶或网站创建的实例、同步与条目，以及试用 |
| 媒体 | `images` | Cloudflare Images 中存储的图片及其地址、元数据和访问限制，从文件或网址上传，变体，已存储的数量与上限 |
| | `stream` | Cloudflare Stream 中的视频及其状态、地址和嵌入代码，观看限制，签名地址，字幕和下载，从文件或网址上传，直播输入及其密钥，已存储的分钟数 |
| | `realtime` | Realtime：SFU 应用和 TURN 密钥，创建时显示一次私密密钥 |
| 网络与安全 | `access` | 应用、策略及其测试、用户组、登录方式、服务令牌、用户及其会话和席位、登录日志、会话时长和登录页 |
| | `gateway` | DNS 策略及其顺序、网络和 HTTP 策略的开关、DNS 位置、列表、随时间变化以及按域名、决定和策略统计的 DNS 查询 |
| | `devices` | 装有客户端的设备及其使用者、撤销设备、客户端配置文件及其拆分隧道和本地域名 |
| | `tunnels` | Cloudflare Tunnel：状态、主机名及其 DNS 记录和源站设置、私有路由与虚拟网络、连接器及其实时日志、令牌 |
| | `vpc` | Workers VPC：Worker 和 Hyperdrive 通过隧道访问的私有主机，及其端口、DNS 服务器和 TLS |
| | `turnstile` | 小组件、它们的密钥和质询的通过率 |
| | `lists` | IP 地址、主机名、AS 号和重定向的列表，CSV 导入，批量重定向 |
| | `securitycenter` | 按严重程度查看安全洞察、涉及对象和处理方法，归档和恢复 |
| | `urlscanner` | URL 扫描：以不公开或公开方式扫描网址，查看用你的凭据做过的扫描，以及每次的结果：结论、截图、最终到达的地址、证书和页面发出的每个请求 |
| 管理账户 | `account` | 账户的名称、滥用举报联系人和双因素要求；你的个人资料、所属账户、收到的邀请 |
| | `members` | 账户里的人、他们的角色、邀请 |
| | `tokens` | 用户与账户的 API 令牌，可从零或从 Cloudflare 的模板创建 |
| | `audit` | 谁改了账户里的什么，改之前是什么；按操作者、操作、网站、结果、产品和资源筛选；导出为 CSV 或 JSON |
| | `logpush` | 账户和每个网站的 Logpush 作业：发送什么、发到哪里、上次成功和上次失败，启用和停用，新建发往 R2 或 HTTPS 地址的作业 |
| | `notifications` | Cloudflare 就哪些事通知谁，Webhook、PagerDuty 服务、已发送的通知 |
| | `billing` | 按产品和日期的用量与费用、消费限额和预算提醒、订阅、账单历史 |

发布由多个模块组成或带静态资源的 Worker，只有客户端能做（[发布 Worker](clients.md#发布-worker)）。界面上可以用单个文件新建 Worker，或为它上传新版本。

## 网站的服务

在控制台里，它们从网站的页面打开：

| 包 | 内容 |
| --- | --- |
| `dns` | 所有类型的 DNS 记录及其标签，批量更改或删除，扫描域名在别处的记录，随时间变化以及按名称、类型和应答统计的 DNS 查询，DNSSEC，DNS 设置，区域文件导入导出 |
| `email` | Email Routing：规则、目标地址、兜底规则、DNS 记录，以及活动：各种结果的邮件数量趋势和逐封记录。Email Sending：发送域名及其 DNS 记录、禁止发送的地址、测试邮件。身份验证：SPF 和 DMARC 记录及各自的编辑表单、SPF 记录检查，以及 Cloudflare 是否接收 DMARC 报告 |
| `rules` | 重定向、URL 重写、标头、缓存、配置、源站与压缩规则，自定义错误（均可从模板开始），错误页面，代码片段，Cloud Connector，托管转换，URL 规范化，页面规则，跟踪请求匹配哪些规则 |
| `firewall` | WAF 自定义规则（可从模板开始）、IP 访问规则、速率限制规则、托管规则（启用规则集、OWASP 敏感度、更改单条规则、例外、泄露密码检测、HTTP DDoS 防护的敏感度）、自动程序设置、security.txt、访客浏览器加载的脚本、安全事件（可筛选，并统计最多的 IP 地址、国家/地区、路径、主机和规则） |
| `loadbalancing` | 网站的负载均衡器及其服务器池的顺序；服务器池及其服务器的健康状况，可逐个关闭和启用；监视器 |
| `customhostnames` | Cloudflare for SaaS 的自定义主机名及其状态、证书和所有者需要添加的记录，备用源站 |
| `zaraz` | Zaraz 加载的第三方工具，可逐个开关；触发器和变量；发布、已发布的版本并可恢复、导出 |
| `waitingrooms` | 等候室：访客在哪里排队、放行多少人、启用与停用，以及让所有人排队 |
| `logpush` | 该网站的 Logpush 作业，在那里叫**日志推送** |

`zones` 包还把网站自己的页面做成了单独的界面：`ZoneView`、`Caching`、`SSL`、`Security`、`Speed`、`SpeedTests`、`HealthChecks` 和 `Crawlers`。
