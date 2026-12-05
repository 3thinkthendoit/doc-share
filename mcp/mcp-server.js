#!/usr/bin/env node
/**
 * DocShare MCP Server（零依赖，Node >= 18，stdio 传输）
 *
 * 把 DocShare 开放平台 API（/openapi/v1，HMAC-SHA256 签名）包装成 MCP 工具，
 * 供 CodeBuddy / Claude / Cursor 等 AI 客户端直接创建、更新、检索文档。
 *
 * 密钥配置（二选一，环境变量优先）：
 *   1. 环境变量：DOC_SHARE_BASE_URL / DOC_SHARE_APP_KEY / DOC_SHARE_SECRET
 *   2. 配置文件：mcp/mcp.config.json（参考 mcp/mcp.config.example.json，已被 .gitignore 忽略）
 *
 * 客户端接入示例（CodeBuddy / Claude Desktop 的 mcpServers 配置）：
 *   {
 *     "mcpServers": {
 *       "docshare": {
 *         "command": "node",
 *         "args": ["D:/code/go/doc-share/mcp/mcp-server.js"],
 *         "env": { "DOC_SHARE_BASE_URL": "http://your-server:9000",
 *                  "DOC_SHARE_APP_KEY": "ak_xxx", "DOC_SHARE_SECRET": "sk_xxx" }
 *       }
 *     }
 *   }
 *
 * 密钥在 DocShare 后台 /console/apikeys 创建（Secret 仅创建时显示一次）。
 * 密钥属主即文档所有者：viewer 的密钥只能操作自己的资源，与后台权限一致。
 */
'use strict';

const crypto = require('crypto');
const fs = require('fs');
const path = require('path');

/* ---------- 配置：环境变量优先，其次脚本同目录 mcp.config.json ---------- */

function loadConfig() {
  let file = {};
  try {
    file = JSON.parse(fs.readFileSync(path.join(__dirname, 'mcp.config.json'), 'utf8'));
  } catch (_) { /* 配置文件可选 */ }
  return {
    baseUrl: String(process.env.DOC_SHARE_BASE_URL || file.baseUrl || 'http://127.0.0.1:9000').replace(/\/+$/, ''),
    appKey: String(process.env.DOC_SHARE_APP_KEY || file.appKey || ''),
    secret: String(process.env.DOC_SHARE_SECRET || file.secret || ''),
  };
}

const cfg = loadConfig();

/* ---------- HMAC 签名请求（与服务端 stringToSign 严格对齐） ----------
 * 待签串 = appKey、METHOD、path(不含 query)、timestamp、nonce、hex(sha256(body)) 六段依次用换行符连接
 * 签名   = hex( HMAC-SHA256(secret, 待签串) )
 */
function clean(obj) {
  const out = {};
  for (const [k, v] of Object.entries(obj || {})) {
    if (v !== undefined && v !== null && v !== '') out[k] = v;
  }
  return out;
}

// 列表类工具（list_docs / list_projects / list_categories / list_templates）只保留属主的身份字段：
// 邮箱、手机号、角色、状态等每次列库都重复下发，占一条记录七成体积；详情类工具仍返回完整 owner。
// 白名单而非黑名单，服务端以后给 owner 加字段也不会跟着膨胀；owner 为空 / 缺失的记录原样返回。
function compactOwners(result) {
  if (!result || typeof result !== 'object' || !Array.isArray(result.data)) return result;
  return {
    ...result,
    data: result.data.map((item) => {
      if (!item || typeof item !== 'object' || !item.owner || typeof item.owner !== 'object') return item;
      const { id, username, nickname } = item.owner;
      return { ...item, owner: { id, username, nickname } };
    }),
  };
}

// 本地文件全量替换的大小上限：与服务端开放 API 请求体上限（2MB）对齐，超限在本地提前报错
const REPLACE_BODY_MAX_BYTES = 2 * 1024 * 1024 - 4 * 1024; // 序列化后请求体上限（留 4KB 余量）
const REPLACE_FILE_MAX_BYTES = 2 * 1024 * 1024 - 64 * 1024; // 文件大小粗筛，避免读入明显超限的文件

// 全量替换后的响应精简：去掉回显的正文与属主全量字段，只留定位 / 版本信息，避免长文再次占满上下文
function summarizeDocResult(res, sentContent) {
  const d = res && typeof res === 'object' && res.data && typeof res.data === 'object' ? res.data : null;
  if (!d) return res;
  const out = {};
  for (const k of ['id', 'title', 'type', 'version', 'content_version', 'project_id', 'category_id', 'slug', 'updated_at', 'updated_via']) {
    if (d[k] !== undefined) out[k] = d[k];
  }
  out.content_length = typeof d.content === 'string' ? d.content.length : String(sentContent || '').length;
  return { data: out };
}

async function apiCall(method, pathname, query, body, extraHeaders) {
  if (!cfg.appKey || !cfg.secret) {
    throw new Error('未配置密钥：请设置环境变量 DOC_SHARE_APP_KEY / DOC_SHARE_SECRET，或在 mcp/ 目录创建 mcp.config.json（参考 mcp/mcp.config.example.json）');
  }
  let url = cfg.baseUrl + pathname;
  const qs = new URLSearchParams(clean(query)).toString();
  if (qs) url += '?' + qs;

  // body 可为对象（JSON）或 Buffer（multipart 二进制）；签名为 sha256(原始字节)，两者通用
  const bodyBuf = Buffer.isBuffer(body) ? body : Buffer.from(body ? JSON.stringify(body) : '', 'utf8');
  const ts = String(Math.floor(Date.now() / 1000));
  const nonce = crypto.randomBytes(16).toString('hex'); // 32 位，满足服务端 8~64 位要求
  const bodyHash = crypto.createHash('sha256').update(bodyBuf).digest('hex');
  const sts = [cfg.appKey, method, pathname, ts, nonce, bodyHash].join('\n');
  const sig = crypto.createHmac('sha256', cfg.secret).update(sts, 'utf8').digest('hex');

  const headers = {
    'Content-Type': extraHeaders && extraHeaders.contentType ? extraHeaders.contentType : 'application/json',
    'X-App-Key': cfg.appKey,
    'X-Timestamp': ts,
    'X-Nonce': nonce,
    'X-Signature': sig,
  };

  const res = await fetch(url, {
    method,
    headers,
    body: method === 'GET' || method === 'DELETE' ? undefined : bodyBuf,
  });
  const text = await res.text();
  if (!res.ok) {
    throw new Error(`HTTP ${res.status}: ${text.slice(0, 500)}`);
  }
  try {
    return JSON.parse(text);
  } catch (_) {
    return text;
  }
}

/* ---------- 工具定义 ---------- */

const num = { type: 'number', description: '数字 ID' };

// 画布 JSON schema 说明（与前端 json_editor.js / embeds.js 的解析逻辑严格对齐），
// 拼进工具描述里，LLM 在 tools/list 阶段即可学到格式
const CANVAS_DOC = [
  '',
  '【画布 content 格式】mindmap/board 的 content 必须是 JSON.stringify 后的字符串；drawio 的 content 是 mxfile XML 字符串，三种格式：',
  '',
  '【mindmap】simple-mind-map 节点树。最小可用结构（推荐，编辑器自动补布局/主题）：',
  '{"data":{"text":"中心主题"},"children":[{"data":{"text":"分支一"}},{"data":{"text":"分支二"},"children":[{"data":{"text":"子节点"}}]}]}',
  '节点字段：data:{text(必填), note, icon:[], tag:[], image, hyperlink}；children 为子节点数组（可省略）。',
  '完整包装形态（系统保存后的存储格式，二者均被接受）：{"root":<根节点>,"layout":"mindMap|logicalStructure|organizationStructure|timeline|fishbone 等","theme":"classicBlue|classicGreen|blueSky 等主题名","view":{"transform":{"scale":1,"x":0,"y":0},"state":{}}}',
  '',
  '【board】标准 Excalidraw scene：',
  '{"type":"excalidraw","version":2,"source":"doc-share","elements":[...],"appState":{"viewBackgroundColor":"#ffffff"},"files":{}}',
  '元素通用字段：type("rectangle"|"ellipse"|"diamond"|"text"|"arrow"|"line"|"freedraw"|"image"), id, x, y, width, height, angle:0, strokeColor:"#1e1e1e", backgroundColor("transparent"=无填充), fillStyle("solid"|"hachure"), strokeWidth:2, strokeStyle("solid"|"dashed"), roughness:1, opacity:100, roundness:null, seed/version/versionNonce(任意整数), isDeleted:false, boundElements:null, updated(毫秒时间戳), link:null, locked:false。',
  '矩形示例：{"type":"rectangle","id":"r1","x":100,"y":80,"width":180,"height":70,"angle":0,"strokeColor":"#1e1e1e","backgroundColor":"#a5d8ff","fillStyle":"solid","strokeWidth":2,"strokeStyle":"solid","roughness":1,"opacity":100,"roundness":null,"seed":101,"version":1,"versionNonce":101,"isDeleted":false,"boundElements":null,"updated":1700000000000,"link":null,"locked":false}',
  '文本示例：{"type":"text","id":"t1","x":110,"y":95,"width":80,"height":25,"text":"节点文字","fontSize":20,"fontFamily":1,"textAlign":"left","verticalAlign":"top","containerId":null,"originalText":"节点文字","lineHeight":1.25}（其余字段同通用字段）',
  '箭头示例：{"type":"arrow","id":"a1","x":280,"y":115,"width":100,"height":0,"points":[[0,0],[100,0]],"startBinding":null,"endBinding":null,"startArrowhead":null,"endArrowhead":"arrow","lastCommittedPoint":null,"elbowed":false}（其余字段同通用字段）',
  '',
  '【drawio】未压缩 mxfile XML 字符串（注意：content 传 XML 本身，不是 JSON）：',
  '<mxfile host="doc-share"><diagram id="page-1" name="Page-1"><mxGraphModel dx="1000" dy="700" grid="1" gridSize="10" guides="1" page="1" pageWidth="850" pageHeight="1100"><root><mxCell id="0"/><mxCell id="1" parent="0"/><mxCell id="2" value="开始" style="rounded=1;whiteSpace=wrap;html=1;" vertex="1" parent="1"><mxGeometry x="120" y="80" width="120" height="48" as="geometry"/></mxCell><mxCell id="3" value="处理" style="rounded=0;whiteSpace=wrap;html=1;" vertex="1" parent="1"><mxGeometry x="120" y="200" width="120" height="48" as="geometry"/></mxCell><mxCell id="4" style="edgeStyle=orthogonalEdgeStyle;html=1;" edge="1" parent="1" source="2" target="3"><mxGeometry relative="1" as="geometry"/></mxCell></root></mxGraphModel></diagram></mxfile>',
  '要点：图形 = mxCell(vertex=1, style 决定形状如 rounded=1 圆角框/ellipse 椭圆/rhombus 菱形, mxGeometry 给 x/y/width/height)；连线 = mxCell(edge=1, source/target 指向节点 id)；id 全局唯一；节点文字放 value 属性。常用 style：rounded=1 圆角矩形、ellipse 椭圆、rhombus 菱形、shape=parallelogram 平行四边形、text 纯文字。',
  '',
  '生成技巧：先规划坐标再成批生成元素，id 用短随机串且全局唯一；次要字段可省略，渲染端会补默认值。拿不准时先用 docshare_get_doc 读一篇同类文档作为范例。',
].join('\n');

const docSchema = {
  type: 'object',
  properties: {
    id: { ...num, description: '文档 ID' },
    title: { type: 'string', description: '文档标题（更新时留空表示不修改）' },
    version: { type: 'string', description: '业务版本号（只读，系统自动生成 v1.0.N，从 v1.0.0 起每次内容保存 +1；传入值被忽略）' },
    content: { type: 'string', description: '内容（markdown 正文 / mindmap·board 画布 JSON / drawio mxfile XML）；更新时可选，未传表示不修改，传值整体覆盖' },
    project_id: { type: 'number', description: '所属项目 ID（0=未分组；只能归属到密钥属主自己的项目）' },
    category_id: { type: 'number', description: '所属分类 ID（0=未分类；同上）' },
  },
  required: ['id'],
};
docSchema.properties.content.description += CANVAS_DOC;

const TOOLS = [
  {
    name: 'docshare_whoami',
    description: '查询当前密钥（AppKey）对应的用户：id / username / nickname / role / status / app_key；不含邮箱与手机号。用于确认「我是谁」、排查权限问题',
    schema: { type: 'object', properties: {} },
    async run() {
      return apiCall('GET', '/openapi/v1/me');
    },
  },
  {
    name: 'docshare_list_docs',
    description: '列出/搜索 DocShare 文档（分页，不含正文），含 type 字段（markdown/mindmap/board/drawio/html），可按关键词全文搜索并按项目/分类过滤',
    schema: {
      type: 'object',
      properties: {
        page: { type: 'number', description: '页码，从 1 开始，默认 1' },
        size: { type: 'number', description: '每页条数，1~100，默认 15' },
        q: { type: 'string', description: '关键词，匹配标题/路径/正文（与 Web 文档列表、AI 智能体搜索同一套底层；配置 ES 时走全文检索，否则 MySQL LIKE）' },
        project_id: { type: 'number', description: '按项目 ID 过滤' },
        category_id: { type: 'number', description: '按分类 ID 过滤' },
      },
    },
    async run(args) {
      return compactOwners(await apiCall('GET', '/openapi/v1/docs', args));
    },
  },
  {
    name: 'docshare_search_docs',
    description:
      '知识库检索：RAG 就绪时走向量+全文混合召回并返回命中片段（mode=rag），否则退回关键词搜索（mode=keyword）。' +
      '回答"知识库里怎么规定的/有没有相关文档"时优先用此工具，再用 docshare_get_doc 读全文。',
    schema: {
      type: 'object',
      properties: {
        q: { type: 'string', description: '查询文本（必填）' },
        project_id: { type: 'number', description: '限定项目（知识库）ID，推荐总是传' },
        category_id: { type: 'number', description: '限定分类 ID' },
        limit: { type: 'number', description: '返回条数，默认 5，最大 20' },
        mode: { type: 'string', enum: ['auto', 'keyword'], description: 'auto=优先 RAG；keyword=强制关键词' },
      },
      required: ['q'],
    },
    async run(args) {
      return apiCall('GET', '/openapi/v1/docs/search', args);
    },
  },
  {
    name: 'docshare_get_doc',
    description: '读取单个文档完整内容：markdown 返回正文；mindmap/board 返回画布 JSON、drawio 返回 mxfile XML（其结构可直接作为创建/更新同类文档的 content 范例）；html 返回站点 manifest（单页 HTML 原文请用 docshare_get_html_page）',
    schema: docSchema,
    async run(args) {
      return apiCall('GET', `/openapi/v1/docs/${Number(args.id)}`);
    },
  },
  {
    name: 'docshare_create_doc',
    description: '创建文档：type=markdown（默认，content 为 Markdown 正文）或 mindmap/board（content 为画布 JSON）/ drawio；单页 HTML（试卷/简历）请用 docshare_create_html_page；多文件整站用 docshare_upload_html',
    schema: {
      type: 'object',
      properties: {
        title: { type: 'string', description: '文档标题（必填）' },
        type: { type: 'string', enum: ['markdown', 'mindmap', 'board', 'drawio'], description: '文档类型，默认 markdown' },
        content: { type: 'string', description: 'markdown 正文 / 画布 JSON / drawio mxfile XML 字符串' + CANVAS_DOC },
        project_id: { type: 'number', description: '所属项目 ID（可选，0=未分组）' },
        category_id: { type: 'number', description: '所属分类 ID（可选，0=未分类）' },
      },
      required: ['title'],
    },
    async run(args) {
      return apiCall('POST', '/openapi/v1/docs', null, clean({
        title: args.title, type: args.type, content: args.content,
        project_id: args.project_id, category_id: args.category_id,
      }));
    },
  },
  {
    name: 'docshare_import_from_url',
    description: '从公网 http(s) 链接抓取页面正文，创建可编辑的 Markdown 文档。拒绝内网、本机和保留地址',
    schema: {
      type: 'object',
      properties: {
        url: { type: 'string', description: '以 http:// 或 https:// 开头的公网地址' },
        title: { type: 'string', description: '文档标题（可选，默认用页面标题）' },
        project_id: { type: 'number', description: '所属项目 ID（可选，0=未分组）' },
        category_id: { type: 'number', description: '所属分类 ID（可选，0=未分类）' },
      },
      required: ['url'],
    },
    async run(args) {
      return apiCall('POST', '/openapi/v1/docs/from-url', null, clean({
        url: args.url, title: args.title,
        project_id: args.project_id, category_id: args.category_id,
      }));
    },
  },
  {
    name: 'docshare_update_doc',
    description: '更新文档：content 未传 = 不修改（只改标题/归属安全）；传值 = 整体覆盖。version 由系统自动递增（内容变更时 +1），无需也不可手工传入。html 类型拒绝改 content，单页请用 docshare_replace_html_page',
    schema: docSchema,
    async run(args) {
      const body = clean({
        title: args.title, content: args.content,
        project_id: args.project_id, category_id: args.category_id,
      });
      return apiCall('PUT', `/openapi/v1/docs/${Number(args.id)}`, null, body);
    },
  },
  {
    name: 'docshare_replace_doc_from_file',
    description:
      '用 MCP 运行机器上的本地文件【全量替换】文档正文（markdown 正文 / mindmap·board 画布 JSON / drawio mxfile XML）。' +
      '正文由 MCP 进程直接读文件，不经过模型输出，适合几十 KB 的长文档整体覆盖（update_doc 需把全文放进参数，长文会被截断）。' +
      '可选 base_version（取自 docshare_get_doc 的 content_version）做乐观锁，不一致返回 409；可同时改 title / project_id / category_id。' +
      '响应只返回元信息（id / version / content_version / content_length 等），不回显正文。html 类型不支持',
    schema: {
      type: 'object',
      properties: {
        id: { ...num, description: '文档 ID' },
        file_path: { type: 'string', description: '本地文件绝对路径（MCP 运行机器上可读，UTF-8 文本，≤ 2MB）' },
        base_version: { type: 'number', description: '可选：乐观锁，docshare_get_doc 返回的 content_version；不一致时拒绝覆盖' },
        title: { type: 'string', description: '可选：同时修改标题' },
        project_id: { type: 'number', description: '可选：所属项目 ID（0=未分组）' },
        category_id: { type: 'number', description: '可选：所属分类 ID（0=未分类）' },
      },
      required: ['id', 'file_path'],
    },
    async run(args) {
      const id = Number(args.id);
      if (!Number.isInteger(id) || id <= 0) throw new Error('id 必须为正整数');
      if (!args.file_path || !path.isAbsolute(String(args.file_path))) {
        throw new Error('file_path 必须为本地文件绝对路径');
      }
      const stat = fs.statSync(args.file_path);
      if (!stat.isFile()) throw new Error('file_path 不是文件: ' + args.file_path);
      if (stat.size === 0) throw new Error('文件为空，拒绝用空内容覆盖文档');
      if (stat.size > REPLACE_FILE_MAX_BYTES) {
        throw new Error(`文件过大（${stat.size} 字节），上限 ${REPLACE_FILE_MAX_BYTES} 字节`);
      }
      // 去掉 UTF-8 BOM（Windows 编辑器常带），避免污染正文首行
      const content = fs.readFileSync(args.file_path, 'utf8').replace(/^\uFEFF/, '');
      const body = clean({
        title: args.title, content,
        base_version: args.base_version,
        project_id: args.project_id, category_id: args.category_id,
      });
      // 服务端按序列化后的请求体限长（换行/引号转义会使体积大于文件），故以实际 JSON 字节数二次校验
      const bodyBytes = Buffer.byteLength(JSON.stringify(body), 'utf8');
      if (bodyBytes > REPLACE_BODY_MAX_BYTES) {
        throw new Error(`序列化后的请求体 ${bodyBytes} 字节，超过开放 API 上限 ${REPLACE_BODY_MAX_BYTES} 字节；请拆分文档`);
      }
      // project_id / category_id 允许显式传 0（清空），clean 会保留 0，仅剔除 undefined/null/''
      const res = await apiCall('PUT', `/openapi/v1/docs/${id}`, null, body);
      return summarizeDocResult(res, content);
    },
  },
  {
    name: 'docshare_create_html_page',
    description: '创建单页 HTML 文档（试卷、简历、海报等）。在 html 传入完整自包含 HTML（CSS/JS 内联）；误用 content 时服务端也会当作 html 别名。与站内 create_html_page 对齐',
    schema: {
      type: 'object',
      properties: {
        title: { type: 'string', description: '文档标题（必填）' },
        html: { type: 'string', description: '完整 HTML 页面（含 <!DOCTYPE html> 或 <html>；优先）' },
        content: { type: 'string', description: '可选：html 为空时作别名' },
        project_id: { type: 'number', description: '所属项目 ID（可选，0=未分组）' },
        category_id: { type: 'number', description: '所属分类 ID（可选，0=未分类）' },
      },
      required: ['title'],
    },
    async run(args) {
      const html = String(args.html || args.content || '').trim();
      return apiCall('POST', '/openapi/v1/docs/html-page', null, clean({
        title: args.title, html,
        project_id: args.project_id, category_id: args.category_id,
      }));
    },
  },
  {
    name: 'docshare_get_html_page',
    description: '读取单页 HTML 文档的入口页原文（仅单文件站点）。改页流程：先 get → 修改 → docshare_replace_html_page',
    schema: { type: 'object', properties: { id: num }, required: ['id'] },
    async run(args) {
      return apiCall('GET', `/openapi/v1/docs/${Number(args.id)}/html-page`);
    },
  },
  {
    name: 'docshare_replace_html_page',
    description: '整页替换单页 HTML 文档入口（属主密钥）。须先 docshare_get_html_page 并回传 content_version 作为 base_version；页面写在 html（content 可作别名）。仅支持单文件站点',
    schema: {
      type: 'object',
      properties: {
        id: num,
        html: { type: 'string', description: '完整 HTML 页面（含 <!DOCTYPE html> 或 <html>；优先）' },
        content: { type: 'string', description: '可选：html 为空时作别名' },
        base_version: { type: 'number', description: '必填：docshare_get_html_page 返回的 content_version' },
      },
      required: ['id', 'base_version'],
    },
    async run(args) {
      const html = String(args.html || args.content || '').trim();
      return apiCall('PUT', `/openapi/v1/docs/${Number(args.id)}/html-page`, null, clean({
        html, base_version: args.base_version,
      }));
    },
  },
  {
    name: 'docshare_upload_html',
    description: '上传 HTML 整站 zip 创建文档（multipart 二进制直传，站点根须含 index.html；zip 被单层目录包裹时自动剥落）。单页请优先用 docshare_create_html_page。创建后可经 docshare_update_doc 改标题/归属',
    schema: {
      type: 'object',
      properties: {
        title: { type: 'string', description: '文档标题（必填）' },
        zip_path: { type: 'string', description: '本地 zip 文件绝对路径（MCP 运行机器上可读）' },
        project_id: { type: 'number', description: '所属项目 ID（可选，0=未分组）' },
        category_id: { type: 'number', description: '所属分类 ID（可选，0=未分类）' },
      },
      required: ['title', 'zip_path'],
    },
    async run(args) {
      const zipData = fs.readFileSync(args.zip_path);
      const boundary = '----docshare' + crypto.randomBytes(12).toString('hex');
      const parts = [];
      // 文本字段清洗 CRLF：防止标题中的换行破坏 multipart 分帧结构
      const textPart = (name, value) =>
        Buffer.from(`--${boundary}\r\nContent-Disposition: form-data; name="${name}"\r\n\r\n${String(value).replace(/\r?\n/g, ' ')}\r\n`, 'utf8');
      parts.push(textPart('title', args.title || ''));
      if (args.project_id !== undefined) parts.push(textPart('project_id', String(args.project_id)));
      if (args.category_id !== undefined) parts.push(textPart('category_id', String(args.category_id)));
      parts.push(Buffer.from(`--${boundary}\r\nContent-Disposition: form-data; name="file"; filename="site.zip"\r\nContent-Type: application/zip\r\n\r\n`, 'utf8'));
      parts.push(zipData);
      parts.push(Buffer.from(`\r\n--${boundary}--\r\n`, 'utf8'));
      const body = Buffer.concat(parts);
      return apiCall('POST', '/openapi/v1/docs/html', null, body, {
        contentType: `multipart/form-data; boundary=${boundary}`,
      });
    },
  },
  {
    name: 'docshare_delete_doc',
    description: '删除文档（不可恢复）',
    schema: docSchema,
    async run(args) {
      return apiCall('DELETE', `/openapi/v1/docs/${Number(args.id)}`);
    },
  },
  {
    name: 'docshare_get_share',
    description: '查询文档分享状态（是否开启、链接、是否有密码、有效期）',
    schema: { type: 'object', properties: { id: num }, required: ['id'] },
    async run(args) {
      return apiCall('GET', `/openapi/v1/docs/${Number(args.id)}/share`);
    },
  },
  {
    name: 'docshare_set_share',
    description: '开启/更新分享链接：默认登录用户不可编辑（can_edit 默认 false，需显式传 true 才开放）。enabled=false 时关闭分享',
    schema: {
      type: 'object',
      properties: {
        id: num,
        enabled: { type: 'boolean', description: 'true=开启/更新分享；false=关闭分享' },
        can_edit: { type: 'boolean', description: '登录用户是否可在线编辑，默认 false（不可编辑）' },
        password: { type: 'string', description: '访问密码（可选；留空表示不修改）' },
        remove_password: { type: 'boolean', description: 'true = 清除已设访问密码（无密码访问）' },
        expire_days: { type: 'number', description: '有效期天数（0=永久，默认 0）' },
      },
      required: ['id', 'enabled'],
    },
    async run(args) {
      const id = Number(args.id);
      if (!args.enabled) {
        return apiCall('DELETE', `/openapi/v1/docs/${id}/share`);
      }
      return apiCall('POST', `/openapi/v1/docs/${id}/share`, null, clean({
        enabled: true,
        can_edit: args.can_edit === true, // 默认登录用户不可编辑
        password: args.password,
        remove_password: args.remove_password === true,
        expire_days: args.expire_days,
      }));
    },
  },
  {
    name: 'docshare_list_projects',
    description: '列出密钥属主的项目（分页）',
    schema: {
      type: 'object',
      properties: {
        page: { type: 'number', description: '页码，从 1 开始，默认 1' },
        size: { type: 'number', description: '每页条数，1~100，默认 15' },
      },
    },
    async run(args) {
      return compactOwners(await apiCall('GET', '/openapi/v1/projects', args));
    },
  },
  {
    name: 'docshare_create_project',
    description: '创建项目',
    schema: {
      type: 'object',
      properties: {
        name: { type: 'string', description: '项目名称（必填，≤100 字）' },
        description: { type: 'string', description: '描述（可选，≤500 字）' },
      },
      required: ['name'],
    },
    async run(args) {
      return apiCall('POST', '/openapi/v1/projects', null, clean(args));
    },
  },
  {
    name: 'docshare_update_project',
    description: '更新项目名称/描述',
    schema: {
      type: 'object',
      properties: {
        id: num,
        name: { type: 'string', description: '项目名称' },
        description: { type: 'string', description: '描述' },
      },
      required: ['id', 'name'],
    },
    async run(args) {
      return apiCall('PUT', `/openapi/v1/projects/${Number(args.id)}`, null, clean({
        name: args.name, description: args.description,
      }));
    },
  },
  {
    name: 'docshare_delete_project',
    description: '删除项目（其下文档回到未分组，不级联删除）',
    schema: { type: 'object', properties: { id: num }, required: ['id'] },
    async run(args) {
      return apiCall('DELETE', `/openapi/v1/projects/${Number(args.id)}`);
    },
  },
  {
    name: 'docshare_list_categories',
    description: '列出密钥属主的分类（分页）',
    schema: {
      type: 'object',
      properties: {
        page: { type: 'number', description: '页码，从 1 开始，默认 1' },
        size: { type: 'number', description: '每页条数，1~100，默认 15' },
      },
    },
    async run(args) {
      return compactOwners(await apiCall('GET', '/openapi/v1/categories', args));
    },
  },
  {
    name: 'docshare_create_category',
    description: '创建分类',
    schema: {
      type: 'object',
      properties: {
        name: { type: 'string', description: '分类名称（必填，≤50 字）' },
        sort: { type: 'number', description: '排序值（可选）' },
      },
      required: ['name'],
    },
    async run(args) {
      return apiCall('POST', '/openapi/v1/categories', null, clean(args));
    },
  },
  {
    name: 'docshare_update_category',
    description: '更新分类名称/排序',
    schema: {
      type: 'object',
      properties: {
        id: num,
        name: { type: 'string', description: '分类名称' },
        sort: { type: 'number', description: '排序值' },
      },
      required: ['id', 'name'],
    },
    async run(args) {
      return apiCall('PUT', `/openapi/v1/categories/${Number(args.id)}`, null, clean(args));
    },
  },
  {
    name: 'docshare_delete_category',
    description: '删除分类（其下文档变为未分类）',
    schema: { type: 'object', properties: { id: num }, required: ['id'] },
    async run(args) {
      return apiCall('DELETE', `/openapi/v1/categories/${Number(args.id)}`);
    },
  },
  {
    name: 'docshare_list_templates',
    description: '列出文档模板（分页，不含内容）：自己创建的 + 绑定到所参与项目的（项目成员可共用）',
    schema: {
      type: 'object',
      properties: {
        page: { type: 'number', description: '页码，从 1 开始，默认 1' },
        size: { type: 'number', description: '每页条数，1~100，默认 15' },
      },
    },
    async run(args) {
      return compactOwners(await apiCall('GET', '/openapi/v1/templates', args));
    },
  },
  {
    name: 'docshare_get_template',
    description: '读取模板完整内容（markdown 正文 / 画布 JSON / drawio mxfile XML），可作为创建文档的初始内容范例',
    schema: { type: 'object', properties: { id: num }, required: ['id'] },
    async run(args) {
      return apiCall('GET', `/openapi/v1/templates/${Number(args.id)}`);
    },
  },
  {
    name: 'docshare_create_template',
    description: '创建文档模板：type 支持 markdown / mindmap / board / drawio（html 整站不支持）',
    schema: {
      type: 'object',
      properties: {
        name: { type: 'string', description: '模板名称（必填，≤100 字）' },
        type: { type: 'string', enum: ['markdown', 'mindmap', 'board', 'drawio'], description: '文档类型，默认 markdown' },
        content: { type: 'string', description: '模板初始内容：markdown 正文 / 画布 JSON / drawio mxfile XML 字符串' + CANVAS_DOC },
        project_id: { type: 'number', description: '绑定项目 ID（可选；绑定后项目成员可共用该模板，0=个人私有）' },
        category_id: { type: 'number', description: '绑定分类 ID（可选；用模板创建文档时默认带入该分类，0=不绑定）' },
      },
      required: ['name'],
    },
    async run(args) {
      return apiCall('POST', '/openapi/v1/templates', null, clean(args));
    },
  },
  {
    name: 'docshare_update_template',
    description: '更新模板（仅属主可操作；未传字段不修改，project_id / category_id 传 0 表示解除绑定）',
    schema: {
      type: 'object',
      properties: {
        id: num,
        name: { type: 'string', description: '模板名称' },
        type: { type: 'string', enum: ['markdown', 'mindmap', 'board', 'drawio'], description: '文档类型' },
        content: { type: 'string', description: '模板内容（传值整体覆盖，未传不修改）' },
        project_id: { type: 'number', description: '绑定项目 ID（0=个人私有）' },
        category_id: { type: 'number', description: '绑定分类 ID（0=不绑定）' },
      },
      required: ['id'],
    },
    async run(args) {
      return apiCall('PUT', `/openapi/v1/templates/${Number(args.id)}`, null, clean(args));
    },
  },
  {
    name: 'docshare_delete_template',
    description: '删除模板（仅属主可操作，不影响已创建的文档）',
    schema: { type: 'object', properties: { id: num }, required: ['id'] },
    async run(args) {
      return apiCall('DELETE', `/openapi/v1/templates/${Number(args.id)}`);
    },
  },
];

/* ---------- MCP stdio（JSON-RPC 2.0，按行分帧） ---------- */

function send(obj) {
  process.stdout.write(JSON.stringify(obj) + '\n');
}

function reply(id, result) {
  send({ jsonrpc: '2.0', id, result });
}

function replyErr(id, code, message) {
  send({ jsonrpc: '2.0', id, error: { code, message } });
}

function handleLine(line) {
  let msg;
  try {
    msg = JSON.parse(line);
  } catch (_) {
    return; // 忽略无法解析的行
  }
  const { id, method, params } = msg;

  if (method === 'initialize') {
    // 协商协议版本：客户端请求的版本受支持则回显，否则回落到广泛兼容的 2024-11-05
    const known = ['2024-11-05', '2025-03-26', '2025-06-18'];
    const requested = params && params.protocolVersion;
    const ver = known.includes(requested) ? requested : '2024-11-05';
    reply(id, {
      protocolVersion: ver,
      capabilities: { tools: { listChanged: false } },
      serverInfo: { name: 'docshare-mcp', version: '1.2.0' },
    });
    return;
  }
  if (id === undefined || id === null) {
    return; // 通知（notifications/initialized 等）：不回包
  }
  switch (method) {
    case 'ping':
      reply(id, {});
      return;
    case 'tools/list':
      reply(id, {
        tools: TOOLS.map((t) => ({ name: t.name, description: t.description, inputSchema: t.schema })),
      });
      return;
    case 'tools/call':
      handleToolCall(id, params || {});
      return;
    default:
      replyErr(id, -32601, 'Method not found: ' + method);
  }
}

async function handleToolCall(id, params) {
  const tool = TOOLS.find((t) => t.name === params.name);
  if (!tool) {
    reply(id, { content: [{ type: 'text', text: '未知工具: ' + params.name }], isError: true });
    return;
  }
  try {
    const out = await tool.run(params.arguments || {});
    reply(id, {
      content: [{ type: 'text', text: typeof out === 'string' ? out : JSON.stringify(out, null, 2) }],
    });
  } catch (e) {
    reply(id, {
      content: [{ type: 'text', text: '调用失败: ' + ((e && e.message) || e) }],
      isError: true,
    });
  }
}

process.stdin.setEncoding('utf8');
let buf = '';
process.stdin.on('data', (chunk) => {
  buf += chunk;
  let idx;
  while ((idx = buf.indexOf('\n')) >= 0) {
    const line = buf.slice(0, idx).trim();
    buf = buf.slice(idx + 1);
    if (line) handleLine(line);
  }
});
process.stdin.on('end', () => process.exit(0));

process.stderr.write(`[docshare-mcp] 已启动 baseUrl=${cfg.baseUrl} appKey=${cfg.appKey ? cfg.appKey[0] + '***' : '(未配置)'}\n`);
