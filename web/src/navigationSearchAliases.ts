// Search vocabulary is intentionally curated instead of generated at runtime:
// short pinyin initials and product terminology are ambiguous, so explicit
// aliases give operators predictable results in both supported UI languages.
export const NAVIGATION_SEARCH_ALIASES = {
  overview: [
    "总览", "概览", "首页", "仪表盘", "控制台", "看板",
    "zonglan", "zong lan", "zl",
    "overview", "home", "dashboard", "summary", "console",
  ],
  "needs-you": [
    "待我处理", "待办", "待处理", "需要我", "审批", "待批准", "待回答",
    "daiwochuli", "dai wo chu li", "dwcl",
    "needs you", "inbox", "waiting on me", "approvals", "to do", "todo", "pending",
  ],
  marketplace: [
    "插件集市", "插件市场", "集市", "扩展市场",
    "chajianjishi", "cha jian ji shi", "cjjs",
    "plugin marketplace", "marketplace", "plugins", "store",
  ],
  agents: [
    "智能体", "助手", "机器人", "AI 助手", "代理",
    "zhinengti", "zhi neng ti", "znt",
    "agent", "agents", "assistant", "bot", "ai agent",
    // An agent's channels, scheduled tasks, triggers and meetings open from
    // its row.
    "渠道", "连接器", "接入", "消息渠道", "qudao", "qu dao", "qd",
    "channel", "channels", "connector",
    "飞书", "feishu", "lark", "slack", "telegram", "discord", "钉钉", "dingtalk", "微信", "wechat", "weixin",
    "定时任务", "定时", "计划任务", "周期任务", "Cron", "dingshirenwu", "ding shi ren wu", "dsrw",
    "schedule", "schedules", "scheduled task", "cron", "recurring task",
    "触发器", "Webhook", "入站", "chufaqi", "chu fa qi", "cfq",
    "trigger", "triggers", "webhook", "inbound",
    "会议", "视频会议", "huiyi", "hui yi", "hy",
    "meeting", "meetings", "video call", "conference", "vc",
  ],
  "super-agents": [
    "超级智能体", "超级 Agent", "工单", "常驻智能体",
    "chaoji", "chao ji", "cjznt",
    "super agent", "super agents", "superagent", "ticket", "proactive",
  ],
  work: [
    "工作与会话", "运行中的工作", "工作", "工单", "任务", "进度", "处理中", "跟进", "定时跟进", "停止任务",
    "yunxingzhong", "yun xing zhong", "yxz", "gongdan", "gong dan", "gd",
    "running work", "work", "ticket", "tickets", "worker", "workers", "follow-up", "follow-ups",
    "in progress", "queue", "stop task", "requests",
    // Session history is a tab of this page.
    "会话", "会话记录", "对话", "聊天", "线程", "历史会话",
    "huihua", "hui hua", "hh", "duihua", "dui hua", "dh",
    "session", "sessions", "chat", "conversation", "thread", "task history",
  ],
  network: [
    "社交", "社交网络", "人脉", "智能体网络", "网络", "名片", "智能体名片", "联系人", "联系申请", "目录", "屏蔽", "私信", "消息", "对等 Hub",
    "shejiao", "she jiao", "sj", "zhinengtiwangluo", "zhi neng ti wang luo", "zntwl", "mingpian", "ming pian", "mp", "lianxiren", "lian xi ren", "lxr",
    "connections", "connection", "social", "social network", "agent network", "network", "card", "cards", "agent card", "contact", "contacts", "contact request",
    "directory", "peer", "peers", "hub", "federation", "block", "messages", "mailbox", "inbox", "direct messages",
  ],
  frameworks: [
    "框架", "智能体框架", "开发框架", "运行时", "SDK",
    "kuangjia", "kuang jia", "kj", "yunxingshi", "yun xing shi", "yxs",
    "framework", "frameworks", "runtime", "agent sdk", "development kit",
    // Models and availability: providers and routing are left to the
    // frameworks and the user's router.
    "模型", "模型列表", "可用性", "测试", "健康检查", "模型健康", "服务商", "路由",
    "moxing", "mo xing", "mx", "keyongxing", "ke yong xing", "kyx",
    "model", "models", "availability", "health check", "test", "provider", "router", "gateway", "magpie",
  ],
  skills: [
    "技能", "能力", "插件", "扩展", "技能市场", "工具市场",
    "jineng", "ji neng", "jn", "chajian", "cha jian", "cj",
    "skill", "skills", "plugin", "plugins", "extension", "capability", "marketplace",
  ],
  mcp: [
    "MCP", "MCP 服务", "工具服务", "模型上下文协议", "注册表", "服务注册",
    "zhucebiao", "zhu ce biao", "zcb", "gongjufuwu", "gong ju fu wu", "gjfw",
    "model context protocol", "mcp server", "tool server", "registry", "tools protocol",
  ],
  memory: [
    "记忆", "知识", "知识库", "上下文", "存储", "长期记忆",
    "jiyi", "ji yi", "jy", "zhishi", "zhi shi", "zs",
    "memory", "memories", "knowledge", "context", "storage", "long term memory",
  ],
  library: [
    "共享库", "共享指令", "共享记忆", "公共指令", "导入框架配置",
    "gongxiangku", "gong xiang ku", "gxk",
    "shared library", "library", "shared instructions", "shared memory", "agents.md", "import from frameworks",
  ],
  observability: [
    "可观测性", "监控", "日志", "链路", "追踪", "指标", "遥测", "告警",
    "keguancexing", "ke guan ce xing", "kgcx", "jiankong", "jian kong", "jk",
    "observability", "monitoring", "monitor", "logs", "logging", "trace", "tracing", "metrics", "telemetry", "alert",
    "opentelemetry", "otel",
    // Answer feedback is a tab of this page.
    "反馈", "答案反馈", "评价", "意见", "评分", "点赞", "差评", "复核",
    "fankui", "fan kui", "fk", "pingjia", "ping jia", "pj",
    "feedback", "rating", "review", "evaluation", "opinion", "thumbs up", "thumbs down",
  ],
  usage: [
    "用量", "用量看板", "账本", "账单", "费用", "成本", "消耗", "Token 用量", "额度", "统计",
    "yongliang", "yong liang", "yl", "zhangben", "zhang ben", "zb",
    "usage", "ledger", "billing", "bill", "cost", "spend", "consumption", "tokens", "quota",
    "statistics", "trend",
  ],
  health: [
    "健康", "健康看板", "连接健康", "可用性", "状态", "故障", "异常", "掉线",
    "jiankang", "jian kang", "jk", "zhuangtai", "zhuang tai", "zt",
    "health", "status", "availability", "connection health", "outage", "offline",
    // Machine resources are a tab of this page.
    "机器状态", "机器监控", "主机监控", "资源监控", "服务器状态", "负载", "磁盘", "内存", "CPU", "网速",
    "jiqizhuangtai", "ji qi zhuang tai", "jqzt", "jiqijiankong", "ji qi jian kong", "jqjk",
    "machine status", "machine monitor", "host monitor", "server status", "fleet health", "resource usage",
    "cpu", "memory", "disk", "load", "network", "uptime",
  ],
  guard: [
    "守卫", "安全", "权限", "策略", "审批", "访问控制", "工具权限", "风控",
    "shouwei", "shou wei", "sw", "quanxian", "quan xian", "qx",
    "guard", "security", "permission", "permissions", "policy", "approval", "access control", "risk control",
  ],
  events: [
    "事件", "事件动作", "事件订阅", "事件回调", "回调", "出站", "订阅", "消息转发", "集成",
    "shijian", "shi jian", "sj", "huidiao", "hui diao", "hd", "dingyue", "ding yue", "dy",
    "event", "events", "event action", "event subscription", "subscription", "callback", "event callback",
    "outbound", "relay", "integration", "automation",
  ],
  machines: [
    "设备", "远程机器", "机器", "主机", "服务器", "电脑", "远端", "SSH 主机", "手机", "配对设备", "连接手机",
    "shebei", "she bei", "sb", "shouji", "shou ji", "yuanchengjiqi", "yuan cheng ji qi", "ycjq", "jiqi", "ji qi", "jq",
    "device", "devices", "phone", "phone app", "paired devices", "pairing", "machine", "machines", "host", "server", "computer", "remote", "remote host", "ssh",
  ],
  accounts: [
    "账号", "账户", "用户", "成员", "管理员", "密码", "登录", "我的设备",
    "zhanghao", "zhang hao", "zhh", "yonghu", "yong hu", "yh", "mima", "mi ma", "mm",
    "account", "accounts", "user", "users", "member", "members", "admin", "administrator",
    "password", "sign in", "login", "my devices",
  ],
  settings: [
    "设置", "偏好设置", "配置", "系统设置", "开机启动", "保持唤醒",
    "shezhi", "she zhi", "sz", "peizhi", "pei zhi", "pz",
    "settings", "setting", "preferences", "preference", "config", "configuration",
    "launch at login", "keep awake",
  ],
} as const;

export type NavigationTabID = keyof typeof NAVIGATION_SEARCH_ALIASES;

export const NAVIGATION_GROUP_SEARCH_ALIASES: Record<string, ReadonlyArray<string>> = {
  agents: [
    "智能体", "AI", "zhinengti", "zhi neng ti", "znt", "agent", "agents", "assistant",
  ],
  operations: [
    "运行与分析", "运维治理", "运行", "分析", "会话记录", "用量", "监控", "日志", "记录",
    "yunxingyufenxi", "yun xing yu fen xi", "yxyfx",
    "runtime analytics", "analytics", "operations", "ops", "governance", "monitoring", "session history", "usage",
  ],
  // Settings took over the former System group; its old names still find it.
  settings: [
    "设置", "系统", "系统管理", "shezhi", "she zhi", "xitong", "xi tong", "xt",
    "settings", "system", "administration", "infrastructure", "system management",
  ],
};
