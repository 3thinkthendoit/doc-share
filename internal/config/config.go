package config

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// placeholderPattern 匹配三种占位符（默认值不允许跨行、不含 '}'）：
//
//	${VAR}       未设置或为空时展开为空字符串（回报 Issue）
//	${VAR:-def}  未设置或为空时使用默认值 def
//	${VAR-def}   仅未设置时使用默认值 def（显式设为空则展开为空）
var placeholderPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(:-|-)?([^}\n]*)\}`)

// placeholderSecret 是公开在仓库中的开发占位密钥，禁止在生产使用
const placeholderSecret = "please-change-this-to-a-long-random-secret"

// Issue 描述加载配置时发现的情况（如变量未设置、使用了默认值），由调用方决定如何输出。
type Issue struct {
	Key    string // 配置键路径，如 database.dsn
	Env    string // 环境变量名
	Reason string
}

// Config 应用全局配置
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Database DatabaseConfig `yaml:"database"`
	Auth     AuthConfig     `yaml:"auth"`
	Upload   UploadConfig   `yaml:"upload"`
	Drawio   DrawioConfig   `yaml:"drawio"`
	Search   SearchConfig   `yaml:"search"`
}

// SearchConfig 文档搜索后端配置。
// 检索链路按优先级自动降级：Elasticsearch → PG 原生全文（仅 PostgreSQL）→ 数据库 LIKE。
// 任一环节未配置 / 连接失败 / 超时 / 查询报错，都降级到下一级，业务无感。
type SearchConfig struct {
	ESURL       string `yaml:"es_url"`        // ES 基础 URL，如 http://es:8080；留空则禁用 ES
	ESIndex     string `yaml:"es_index"`      // 索引名
	ESUsername  string `yaml:"es_username"`   // 可选：HTTP Basic 用户名（与 es_api_key 二选一）
	ESPassword  string `yaml:"es_password"`   // 可选：HTTP Basic 密码
	ESApiKey    string `yaml:"es_api_key"`    // 可选：ES API Key（密钥认证，非空时优先于用户名/密码）
	ESTimeoutMS int    `yaml:"es_timeout_ms"` // 单次 ES 请求超时（毫秒），超时即降级
	SyncMinutes int    `yaml:"sync_minutes"`  // 后台增量同步间隔（分钟），<=0 时用默认值

	// 以下仅 PostgreSQL 生效
	PGFTS          bool `yaml:"pg_fts"`           // 启用 PG 原生全文检索（需 zhparser 扩展）；扩展缺失时自动降级
	RAGSyncMinutes int  `yaml:"rag_sync_minutes"` // 向量索引增量同步间隔（分钟），<=0 时用默认值
	RAGWorkers     int  `yaml:"rag_workers"`      // 向量化并发 worker 数，<=0 时用默认值

	// 部署级向量服务兜底（Docker 镜像内置 sidecar 时由 compose 注入）：
	// 控制台默认 LLM 配置未填「向量模型」时使用；管理员一旦在控制台填写，则以控制台为准。
	// EmbeddingModel 为空 = 不启用兜底，RAG 仅在控制台配置后生效（存量行为）。
	EmbeddingBaseURL string `yaml:"embedding_base_url"` // 如 http://embed:8000/v1
	EmbeddingModel   string `yaml:"embedding_model"`    // 如 BAAI/bge-small-zh-v1.5
	EmbeddingAPIKey  string `yaml:"embedding_api_key"`  // 可选
}

type ServerConfig struct {
	Port string `yaml:"port"` // 监听端口，如 :8080
	Dev  bool   `yaml:"dev"`  // 开发模式：模板/静态资源直读磁盘，改前端无需重启
}

type DatabaseConfig struct {
	// Driver 数据库类型：mysql / postgres。留空时按 DSN 形态自动识别
	// （postgres:// 或 host= → postgres；其余 → mysql），兼容存量部署
	Driver      string `yaml:"driver"`
	DSN         string `yaml:"dsn"` // 对应驱动的 DSN / 连接串
	ShowLog     bool   `yaml:"show_log"`
	MaxOpenConn int    `yaml:"max_open_conn"`
	MaxIdleConn int    `yaml:"max_idle_conn"`
}

type AuthConfig struct {
	SessionSecret   string `yaml:"session_secret"`   // session/HMAC 签名密钥
	DefaultAdmin    string `yaml:"default_admin"`    // 首次启动创建的 admin 用户名
	DefaultPassword string `yaml:"default_password"` // 首次启动创建的 admin 密码
	CookieSecure    bool   `yaml:"cookie_secure"`    // HTTPS 时设 true，为 Cookie 加 Secure
	// 第三方登录：config/环境变量作兜底；系统设置非空优先，且需后台开关开启
	GitHub OAuthProviderConfig `yaml:"github"`
	Google OAuthProviderConfig `yaml:"google"`
	Gitee  OAuthProviderConfig `yaml:"gitee"`
	GitLab OAuthProviderConfig `yaml:"gitlab"` // BaseURL 可填自建 GitLab，空 = https://gitlab.com
	QQ     OAuthProviderConfig `yaml:"qq"`     // QQ 互联：ClientID = APP ID，ClientSecret = APP Key
	TPad   OAuthProviderConfig `yaml:"tpad"`   // Think-TPAD：BaseURL 必填（浏览器访问 Think-TPAD 的地址）
	// OAuthProxy GitHub / Google / gitlab.com 出站代理兜底（vless:// / http:// / socks5://）；
	// 系统设置未填写代理地址时使用，且视为始终启用。Gitee、QQ、自建 GitLab 始终直连。
	OAuthProxy string `yaml:"oauth_proxy"`
}

// OAuthProviderConfig 单个 OAuth 应用凭据；ClientID 为空视为未配置
type OAuthProviderConfig struct {
	ClientID     string `yaml:"client_id"`
	ClientSecret string `yaml:"client_secret"`
	RedirectURL  string `yaml:"redirect_url"` // 可选；空则用站点域名 + /auth/{provider}/callback
	BaseURL      string `yaml:"base_url"`     // 仅 GitLab：自建实例地址，空 = https://gitlab.com
}

// UploadConfig 图片上传存储配置
type UploadConfig struct {
	Dir           string `yaml:"dir"`              // 本地存储根目录
	MaxSizeMB     int    `yaml:"max_size_mb"`      // 单张图片大小上限（MB）
	HTMLMaxSizeMB int    `yaml:"html_max_size_mb"` // HTML 整站解包后总大小上限（MB）
	HTMLMaxFiles  int    `yaml:"html_max_files"`   // HTML 整站文件数上限
}

// DrawioConfig drawio 自托管编辑器（jgraph/drawio webapp，Apache 2.0）接入配置。
// DocShare 与编辑器仅通过 iframe + postMessage（embed proto=json 协议）耦合，
// 编辑器以独立容器/静态站点部署，DocShare 只持有其 URL。
type DrawioConfig struct {
	EditorURL string `yaml:"editor_url"` // 自托管 drawio 基础 URL，如 http://drawio:8080；留空禁用 drawio 文档
}

// Load 从 YAML 文件加载配置。
// 占位符在 YAML 解析之后逐标量展开（而非文本级替换），因此注释不受影响，
// 值中的引号/反斜杠/换行不会破坏文档结构，也不存在跨行结构注入。
// 返回的 issues 供调用方打印（如使用了默认值、变量未设置）。
func Load(path string) (*Config, []Issue, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil, fmt.Errorf("解析 YAML 失败: %w", err)
	}
	var issues []Issue
	if err := expandNode(&doc, "", &issues); err != nil {
		return nil, issues, err
	}
	expanded, err := yaml.Marshal(&doc)
	if err != nil {
		return nil, issues, err
	}
	cfg := &Config{}
	if err := yaml.Unmarshal(expanded, cfg); err != nil {
		return nil, issues, fmt.Errorf("配置字段类型非法（布尔仅接受 true/false，整数需为数字，请检查环境变量取值）: %w", err)
	}
	cfg.applyDefaults()
	if err := cfg.validate(); err != nil {
		return nil, issues, err
	}
	return cfg, issues, nil
}

// expandNode 递归遍历 YAML 节点，对包含占位符的标量值做展开。
// keyPath 用于在告警与错误中定位具体配置项。
func expandNode(n *yaml.Node, keyPath string, issues *[]Issue) error {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			if err := expandNode(c, keyPath, issues); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		// Content 形如 [k1, v1, k2, v2, ...]，只展开值节点
		for i := 0; i+1 < len(n.Content); i += 2 {
			childPath := n.Content[i].Value
			if keyPath != "" {
				childPath = keyPath + "." + childPath
			}
			if err := expandNode(n.Content[i+1], childPath, issues); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			if err := expandNode(c, fmt.Sprintf("%s[%d]", keyPath, i), issues); err != nil {
				return err
			}
		}
	case yaml.ScalarNode:
		if !strings.Contains(n.Value, "${") {
			return nil
		}
		val, got, err := expandString(n.Value, keyPath)
		if err != nil {
			return err
		}
		if val != n.Value {
			n.Value = val
			// 清除原始引号/类型标记，让 yaml 按展开后的值重新推断（如 bool/int）
			n.Style = 0
			n.Tag = ""
		}
		*issues = append(*issues, got...)
	}
	return nil
}

// expandString 展开单个标量值中的占位符；检测未闭合的 ${ 并报错；返回去重后的 Issue。
func expandString(s, key string) (string, []Issue, error) {
	var issues []Issue
	seen := make(map[string]bool)
	report := func(env, reason string) {
		id := key + "|" + env + "|" + reason
		if seen[id] {
			return
		}
		seen[id] = true
		issues = append(issues, Issue{Key: key, Env: env, Reason: reason})
	}
	result := placeholderPattern.ReplaceAllStringFunc(s, func(m string) string {
		sub := placeholderPattern.FindStringSubmatch(m)
		name, op, def := sub[1], sub[2], sub[3]
		v, set := os.LookupEnv(name)
		switch {
		case set && v != "":
			return v
		case op == ":-":
			report(name, "未设置或为空，使用默认值")
			return def
		case op == "-":
			if set {
				return "" // 显式设为空，${VAR-d} 不回退默认值
			}
			report(name, "未设置，使用默认值")
			return def
		default:
			report(name, "未设置或为空，已展开为空")
			return ""
		}
	})
	if i := strings.Index(result, "${"); i >= 0 {
		return "", nil, fmt.Errorf("配置项 %q 存在无法解析的占位符（未闭合或默认值含 '}'）: %.40s...", key, s)
	}
	return result, issues, nil
}

// Load 后校验敏感项。session_secret 缺失或仍为占位值时拒绝启动，
// 本地调试可设 DOC_SHARE_ALLOW_INSECURE_DEFAULTS=true 放行。
func (c *Config) validate() error {
	allowInsecure := os.Getenv("DOC_SHARE_ALLOW_INSECURE_DEFAULTS") == "true"
	// 先校验并归一驱动，避免被下方的 session_secret 提前 return 跳过
	driver, err := normalizeDriver(c.Database.Driver)
	if err != nil {
		return err
	}
	c.Database.Driver = driver
	if c.Auth.SessionSecret == "" {
		if !allowInsecure {
			return fmt.Errorf("auth.session_secret 未配置（请设置环境变量 DOC_SHARE_SESSION_SECRET）；本地调试可设 DOC_SHARE_ALLOW_INSECURE_DEFAULTS=true")
		}
		c.Auth.SessionSecret = placeholderSecret
		return nil
	}
	if c.Auth.SessionSecret == placeholderSecret || len(c.Auth.SessionSecret) < 32 {
		if !allowInsecure {
			return fmt.Errorf("auth.session_secret 为公开占位值或长度不足 32，存在会话伪造风险；请配置随机长密钥，本地调试可设 DOC_SHARE_ALLOW_INSECURE_DEFAULTS=true")
		}
	}
	return nil
}

// normalizeDriver 把 database.driver 归一为 mysql / postgres（容忍 postgresql、pg 及大小写、首尾空白），
// 留空表示按 DSN 自动识别；未知取值拒绝启动。
func normalizeDriver(driver string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "", "mysql":
		return "", nil
	case "postgres", "postgresql", "pg":
		return "postgres", nil
	}
	return "", fmt.Errorf("database.driver 仅支持 mysql / postgres，当前为 %q", driver)
}

func (c *Config) applyDefaults() {
	if c.Server.Port == "" {
		c.Server.Port = ":8080"
	} else if !strings.Contains(c.Server.Port, ":") {
		c.Server.Port = ":" + c.Server.Port // 容忍 DOC_SHARE_PORT=8080 写法
	}
	if c.Auth.DefaultAdmin == "" {
		c.Auth.DefaultAdmin = "admin"
	}
	if c.Auth.DefaultPassword == "" {
		c.Auth.DefaultPassword = "admin123"
	}
	if c.Database.MaxOpenConn <= 0 {
		c.Database.MaxOpenConn = 50
	}
	if c.Database.MaxIdleConn <= 0 {
		c.Database.MaxIdleConn = 10
	}
	if c.Upload.Dir == "" {
		c.Upload.Dir = "./uploads"
	}
	if c.Upload.MaxSizeMB <= 0 {
		c.Upload.MaxSizeMB = 10
	}
	if c.Upload.HTMLMaxSizeMB <= 0 {
		c.Upload.HTMLMaxSizeMB = 100
	}
	if c.Upload.HTMLMaxFiles <= 0 {
		c.Upload.HTMLMaxFiles = 2000
	}
	if c.Search.ESIndex == "" {
		c.Search.ESIndex = "docshare_docs"
	}
	if c.Search.ESTimeoutMS <= 0 {
		c.Search.ESTimeoutMS = 2000
	}
	if c.Search.SyncMinutes <= 0 {
		c.Search.SyncMinutes = 5
	}
	if c.Search.RAGSyncMinutes <= 0 {
		c.Search.RAGSyncMinutes = 5
	}
	if c.Search.RAGWorkers <= 0 {
		c.Search.RAGWorkers = 4
	}
}
