-- OmniReview schema (SQLite)
-- 设计原则：所有唯一约束都是为了对抗「同一个变动被审查两次」，
-- 因为 webhook 与轮询会同时发现同一次 push。

CREATE TABLE IF NOT EXISTS llm_profile (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    base_url    TEXT NOT NULL,
    model       TEXT NOT NULL,
    -- openai | anthropic
    protocol    TEXT NOT NULL DEFAULT 'openai',
    token_enc   TEXT NOT NULL DEFAULT '',
    -- 该模型的思考强度档位：[{"label":"高","extra_body":{"reasoning_effort":"high"}}]
    thinking_options TEXT NOT NULL DEFAULT '[]',
    default_thinking TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);

-- 旧的全局规则库。新安装不再往这里写；已有库在启动时把项目当时选用的条目
-- 抄进 project_rule 后不再读取。表保留是为了迁移能读到旧数据。
CREATE TABLE IF NOT EXISTS rule_set (
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL,
    -- 作用范围 glob，相对仓库根；空串表示全部文件
    path_glob         TEXT NOT NULL DEFAULT '',
    -- Markdown 规则正文，会拼进 <user_task> 的 Review Checklist
    content           TEXT NOT NULL DEFAULT '',
    -- 1=与内置规则叠加（默认）  0=替换内置规则
    merge_system_rule INTEGER NOT NULL DEFAULT 1,
    enabled           INTEGER NOT NULL DEFAULT 1,
    note              TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);

-- 项目自己的规则。一条 = 一个 glob + 一段 Markdown。
-- 不引用全局库：改一条只影响这个项目，复用靠导入导出的快照。
CREATE TABLE IF NOT EXISTS project_rule (
    id                TEXT PRIMARY KEY,
    project_id        TEXT NOT NULL REFERENCES project(id) ON DELETE CASCADE,
    name              TEXT NOT NULL,
    path_glob         TEXT NOT NULL DEFAULT '',
    content           TEXT NOT NULL DEFAULT '',
    merge_system_rule INTEGER NOT NULL DEFAULT 1,
    enabled           INTEGER NOT NULL DEFAULT 1,
    note              TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS project (
    id                  TEXT PRIMARY KEY,
    name                TEXT NOT NULL UNIQUE,
    provider            TEXT NOT NULL DEFAULT 'github',
    repo_full_name      TEXT NOT NULL,
    repo_url            TEXT NOT NULL,
    default_branch      TEXT NOT NULL DEFAULT 'main',
    enabled             INTEGER NOT NULL DEFAULT 1,
    access_token_enc    TEXT NOT NULL DEFAULT '',

    -- 传给 ocr 的参数
    llm_profile_id      TEXT NOT NULL DEFAULT '',
    effort              TEXT NOT NULL DEFAULT 'medium',
    concurrency         INTEGER NOT NULL DEFAULT 2,
    timeout_min         INTEGER NOT NULL DEFAULT 15,
    max_tokens_budget   INTEGER NOT NULL DEFAULT 0,
    rule_path           TEXT NOT NULL DEFAULT '',
    -- 面板里直接编辑的项目级规则（.opencodereview/rule.json 的内容）。
    -- 非空时由 worker 落成临时文件传给 ocr --rule，优先级高于仓库内的 rule.json。
    rules_json          TEXT NOT NULL DEFAULT '',
    -- 选用的规则库条目 id（JSON 数组），决定 --rule 内容
    rule_set_ids        TEXT NOT NULL DEFAULT '[]',
    -- 本次审查采用的思考强度档位名；空 = 用模型配置的默认档位
    thinking            TEXT NOT NULL DEFAULT '',
    exclude             TEXT NOT NULL DEFAULT '',

    -- 门禁：>= report_severity 才回写行级评论，>= notify_severity 才发通知
    report_severity     TEXT NOT NULL DEFAULT 'high',
    notify_severity     TEXT NOT NULL DEFAULT 'high',

    -- JSON 数组：[{"channel":"pr_comment"},{"channel":"webhook","url":"..."}]
    dispatch_json       TEXT NOT NULL DEFAULT '[]',

    -- 第二期：自动修复
    auto_fix            INTEGER NOT NULL DEFAULT 0,
    max_fix_rounds      INTEGER NOT NULL DEFAULT 2,
    -- 同一任务最多自动重试几次（0=不重试）
    max_attempts        INTEGER NOT NULL DEFAULT 3,

    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS review_task (
    id                TEXT PRIMARY KEY,
    project_id        TEXT NOT NULL REFERENCES project(id) ON DELETE CASCADE,
    -- pr_review | code_review
    kind              TEXT NOT NULL,
    -- webhook | poll | manual | api
    trigger_source    TEXT NOT NULL,
    -- 非空时参与幂等唯一索引；为空表示「允许重复创建」（手动重跑）
    dedupe_key        TEXT NOT NULL DEFAULT '',

    pr_number         INTEGER NOT NULL DEFAULT 0,
    title             TEXT NOT NULL DEFAULT '',
    base_ref          TEXT NOT NULL DEFAULT '',
    head_ref          TEXT NOT NULL DEFAULT '',
    base_sha          TEXT NOT NULL DEFAULT '',
    head_sha          TEXT NOT NULL DEFAULT '',
    merge_base_sha    TEXT NOT NULL DEFAULT '',
    -- 本次审查的补充信息（需求背景/关注点），透传给 ocr --background
    background        TEXT NOT NULL DEFAULT '',

    -- queued | running | completed | failed | canceled
    status            TEXT NOT NULL,
    cancel_requested  INTEGER NOT NULL DEFAULT 0,
    -- 任务级重试：已经跑过几次、下次什么时候重排
    attempt           INTEGER NOT NULL DEFAULT 0,
    next_retry_at     TEXT NOT NULL DEFAULT '',

    session_id        TEXT NOT NULL DEFAULT '',
    ocr_status        TEXT NOT NULL DEFAULT '',
    exit_code         INTEGER NOT NULL DEFAULT 0,
    error             TEXT NOT NULL DEFAULT '',
    message           TEXT NOT NULL DEFAULT '',

    files_reviewed    INTEGER NOT NULL DEFAULT 0,
    comments_count    INTEGER NOT NULL DEFAULT 0,
    total_tokens      INTEGER NOT NULL DEFAULT 0,
    elapsed_ms        INTEGER NOT NULL DEFAULT 0,
    -- 原始 JSON 全文，排障时不用回头找文件
    result_json       TEXT NOT NULL DEFAULT '',

    -- ocr 子进程现场：重启后要靠它把「已经启动但没人 wait」的任务认回来
    ocr_pid           INTEGER NOT NULL DEFAULT 0,
    ocr_started_at    TEXT NOT NULL DEFAULT '',
    -- --output 的落点，确定性路径，便于重启后直接读结果
    output_path       TEXT NOT NULL DEFAULT '',

    created_at        TEXT NOT NULL,
    started_at        TEXT NOT NULL DEFAULT '',
    finished_at       TEXT NOT NULL DEFAULT ''
);

-- 幂等：同一项目的同一个 head 只允许一条 PR 审查任务。
-- 用部分索引，让 dedupe_key 为空的手动重跑不受约束。
CREATE UNIQUE INDEX IF NOT EXISTS ux_task_dedupe
    ON review_task(project_id, dedupe_key) WHERE dedupe_key <> '';
CREATE INDEX IF NOT EXISTS ix_task_queue ON review_task(status, created_at);
CREATE INDEX IF NOT EXISTS ix_task_project ON review_task(project_id, created_at DESC);

CREATE TABLE IF NOT EXISTS finding (
    id              TEXT PRIMARY KEY,
    task_id         TEXT NOT NULL REFERENCES review_task(id) ON DELETE CASCADE,
    path            TEXT NOT NULL,
    start_line      INTEGER NOT NULL DEFAULT 0,
    end_line        INTEGER NOT NULL DEFAULT 0,
    severity        TEXT NOT NULL DEFAULT 'medium',
    category        TEXT NOT NULL DEFAULT 'other',
    content         TEXT NOT NULL DEFAULT '',
    existing_code   TEXT NOT NULL DEFAULT '',
    suggestion_code TEXT NOT NULL DEFAULT '',
    -- 由 path+category+existing_code 归一得出，不含行号
    fingerprint     TEXT NOT NULL DEFAULT '',
    -- 相对上一轮是否新增（第二期收敛判定用）
    is_new          INTEGER NOT NULL DEFAULT 1
);

CREATE INDEX IF NOT EXISTS ix_finding_task ON finding(task_id);
CREATE INDEX IF NOT EXISTS ix_finding_fp ON finding(fingerprint);

CREATE TABLE IF NOT EXISTS dispatch (
    id               TEXT PRIMARY KEY,
    task_id          TEXT NOT NULL REFERENCES review_task(id) ON DELETE CASCADE,
    -- pr_summary | pr_line_comment | webhook | wecom
    channel          TEXT NOT NULL,
    target           TEXT NOT NULL DEFAULT '',
    idempotency_key  TEXT NOT NULL DEFAULT '',
    -- pending | ok | failed | skipped
    status           TEXT NOT NULL,
    http_code        INTEGER NOT NULL DEFAULT 0,
    attempts         INTEGER NOT NULL DEFAULT 0,
    last_error       TEXT NOT NULL DEFAULT '',
    -- 外部系统返回的 id：GitHub 评论 id、企业微信返回等，用于后续更新而不是新增
    external_id      TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL,
    UNIQUE(task_id, channel, target)
);

CREATE INDEX IF NOT EXISTS ix_dispatch_task ON dispatch(task_id);

CREATE TABLE IF NOT EXISTS pr_state (
    project_id          TEXT NOT NULL,
    pr_number           INTEGER NOT NULL,
    head_sha            TEXT NOT NULL DEFAULT '',
    last_task_id        TEXT NOT NULL DEFAULT '',
    -- 摘要评论的 GitHub id，重跑时 PATCH 更新，避免一个 PR 挂多份摘要
    summary_comment_id  INTEGER NOT NULL DEFAULT 0,
    fix_rounds          INTEGER NOT NULL DEFAULT 0,
    converged           INTEGER NOT NULL DEFAULT 0,
    last_fingerprints   TEXT NOT NULL DEFAULT '[]',
    updated_at          TEXT NOT NULL,
    PRIMARY KEY (project_id, pr_number)
);

-- 运行期设置：面板可改的非敏感/可轮换配置，优先于启动层 env。
-- 敏感值（仓库令牌、模型 token）不放这里，它们在 project / llm_profile 里单独加密。
CREATE TABLE IF NOT EXISTS setting (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL
);

-- worker 心跳：面板要能回答「为什么任务一直排队」。
-- 一个镜像两个进程，serve 自己看不到 worker 是否活着，只能靠心跳。
CREATE TABLE IF NOT EXISTS worker_heartbeat (
    id         TEXT PRIMARY KEY,
    host       TEXT NOT NULL DEFAULT '',
    pid        INTEGER NOT NULL DEFAULT 0,
    started_at TEXT NOT NULL,
    last_seen  TEXT NOT NULL
);
