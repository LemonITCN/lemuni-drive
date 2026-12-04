-- LemuniDrive 元数据库第一期全部表。
-- 约定：
--   时间一律为 Unix 毫秒（INTEGER），0 表示没有；
--   user_id / owner_id 为 NULL 表示「本机所有者」（对外服务初始化之前没有任何账号，本机控制通道以本机所有者身份行事）；
--   标注「加密」的列存 crypt.Box 的密文，附加数据 = 表名 + 记录 ID + 列名，明文永远不落盘。

-- 账号
CREATE TABLE users (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    username            TEXT    NOT NULL COLLATE NOCASE UNIQUE,
    display_name        TEXT    NOT NULL DEFAULT '',
    password_hash       TEXT    NOT NULL,                 -- argon2id
    is_admin            INTEGER NOT NULL DEFAULT 0,
    disabled            INTEGER NOT NULL DEFAULT 0,
    can_add_storage     INTEGER NOT NULL DEFAULT 1,       -- 可以添加自己的存储（spec §10.3）
    must_change_password INTEGER NOT NULL DEFAULT 0,
    totp_secret         TEXT    NOT NULL DEFAULT '',      -- 加密；已启用的两步验证密钥
    totp_pending        TEXT    NOT NULL DEFAULT '',      -- 加密；正在绑定、尚未确认的新密钥（确认前不影响已启用的密钥）
    totp_enabled        INTEGER NOT NULL DEFAULT 0,
    totp_last_step      INTEGER NOT NULL DEFAULT 0,       -- 最近一次用过的时间步（防重放）
    recovery_codes      TEXT    NOT NULL DEFAULT '[]',    -- 恢复码哈希 JSON 数组
    failed_count        INTEGER NOT NULL DEFAULT 0,       -- 连续失败次数
    lock_count          INTEGER NOT NULL DEFAULT 0,       -- 已被锁定的次数（锁定时长按它翻倍）
    locked_until        INTEGER NOT NULL DEFAULT 0,
    last_failed_at      INTEGER NOT NULL DEFAULT 0,
    password_changed_at INTEGER NOT NULL DEFAULT 0,
    last_login_at       INTEGER NOT NULL DEFAULT 0,
    last_login_ip       TEXT    NOT NULL DEFAULT '',
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
);

-- 浏览器会话（Cookie lemuni_session）
CREATE TABLE sessions (
    id           TEXT    PRIMARY KEY,                     -- 会话令牌的 SHA-256
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    csrf         TEXT    NOT NULL,
    stage        TEXT    NOT NULL,                        -- mfa / totp_setup / done
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    reauth_at    INTEGER NOT NULL DEFAULT 0,
    ip           TEXT    NOT NULL DEFAULT '',
    ua           TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions(user_id);

-- 远程客户端设备令牌（spec §11：空闲 30 天失效）
CREATE TABLE device_tokens (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash   TEXT    NOT NULL UNIQUE,
    name         TEXT    NOT NULL DEFAULT '',             -- 设备名
    platform     TEXT    NOT NULL DEFAULT '',
    version      TEXT    NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER NOT NULL,
    last_ip      TEXT    NOT NULL DEFAULT '',
    ua           TEXT    NOT NULL DEFAULT '',
    reauth_at    INTEGER NOT NULL DEFAULT 0,
    revoked_at   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX device_tokens_user ON device_tokens(user_id);

-- MCP 令牌（个人访问令牌 kind=pat，与 OAuth 授权 kind=oauth 共用；spec §13.3）
CREATE TABLE mcp_tokens (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id      INTEGER REFERENCES users(id) ON DELETE CASCADE,  -- NULL = 本机所有者
    kind         TEXT    NOT NULL DEFAULT 'pat',
    client_id    TEXT    NOT NULL DEFAULT '',             -- OAuth 客户端
    name         TEXT    NOT NULL DEFAULT '',
    note         TEXT    NOT NULL DEFAULT '',
    token_hash   TEXT    NOT NULL DEFAULT '',             -- pat 的 SHA-256；oauth 为空（令牌在 oauth_tokens）
    token_hint   TEXT    NOT NULL DEFAULT '',
    scope        TEXT    NOT NULL DEFAULT '{}',           -- engine.TokenScope JSON
    expires_at   INTEGER NOT NULL DEFAULT 0,              -- 0 = 永不过期
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER NOT NULL DEFAULT 0,
    last_used_ip TEXT    NOT NULL DEFAULT '',
    revoked_at   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX mcp_tokens_user ON mcp_tokens(user_id);
CREATE UNIQUE INDEX mcp_tokens_hash ON mcp_tokens(token_hash) WHERE token_hash <> '';

-- MCP OAuth 2.1（复用 Lemi oauth 的结构）
CREATE TABLE oauth_clients (
    id            TEXT    PRIMARY KEY,
    name          TEXT    NOT NULL,
    redirect_uris TEXT    NOT NULL DEFAULT '[]',
    data          TEXT    NOT NULL DEFAULT '{}',
    created_at    INTEGER NOT NULL
);

CREATE TABLE oauth_codes (
    id         TEXT    PRIMARY KEY,                       -- 授权码的 SHA-256
    client_id  TEXT    NOT NULL,
    user_id    INTEGER REFERENCES users(id) ON DELETE CASCADE,
    data       TEXT    NOT NULL DEFAULT '{}',             -- PKCE、redirect_uri、授权范围等
    expires_at INTEGER NOT NULL
);

CREATE TABLE oauth_tokens (
    id         TEXT    PRIMARY KEY,                       -- 令牌的 SHA-256
    kind       TEXT    NOT NULL,                          -- access | refresh
    client_id  TEXT    NOT NULL,
    user_id    INTEGER REFERENCES users(id) ON DELETE CASCADE,
    grant_id   INTEGER NOT NULL REFERENCES mcp_tokens(id) ON DELETE CASCADE,
    family     TEXT    NOT NULL,                          -- 同一次授权衍生出的全部令牌
    code_id    TEXT    NOT NULL DEFAULT '',               -- 来自哪个授权码（授权码重放时整条链作废）
    expires_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    revoked_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX oauth_tokens_family ON oauth_tokens(family);
CREATE INDEX oauth_tokens_grant ON oauth_tokens(grant_id);
CREATE INDEX oauth_tokens_code ON oauth_tokens(code_id);

-- 远程 LemuniDrive 服务器（spec §11）
CREATE TABLE remotes (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    name           TEXT    NOT NULL COLLATE NOCASE UNIQUE,
    url            TEXT    NOT NULL,
    username       TEXT    NOT NULL DEFAULT '',
    device_token   TEXT    NOT NULL DEFAULT '',          -- 加密
    status         TEXT    NOT NULL DEFAULT 'ok',        -- ok / auth_expired / error / disabled
    status_msg     TEXT    NOT NULL DEFAULT '',
    server_version TEXT    NOT NULL DEFAULT '',
    is_admin       INTEGER NOT NULL DEFAULT 0,           -- 该账号在服务器上是否是管理员
    last_sync_at   INTEGER NOT NULL DEFAULT 0,
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);

-- 存储实例
CREATE TABLE storages (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL COLLATE NOCASE,
    driver     TEXT    NOT NULL,
    config     TEXT    NOT NULL DEFAULT '{}',            -- 非密钥字段 JSON（明文）
    secrets    TEXT    NOT NULL DEFAULT '{}',            -- 密钥字段 JSON：键 → 密文（每个值单独加密，AAD 列名为 secrets:<键>）
    owner_id   INTEGER REFERENCES users(id),             -- NULL = 本机所有者；有存储的账号不能直接删除
    remote_id  INTEGER REFERENCES remotes(id) ON DELETE CASCADE, -- 来自远程服务器时非空
    read_only  INTEGER NOT NULL DEFAULT 0,
    hidden_ai  INTEGER NOT NULL DEFAULT 0,
    disabled   INTEGER NOT NULL DEFAULT 0,
    status     TEXT    NOT NULL DEFAULT 'ok',            -- ok / auth_expired / error / disabled
    status_msg TEXT    NOT NULL DEFAULT '',
    options    TEXT    NOT NULL DEFAULT '{}',            -- 引擎级设置（并发、回收站保留天数等）
    sort       INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
-- 本机存储名字全局唯一（不区分大小写）；同一远程服务器下的存储名字唯一
CREATE UNIQUE INDEX storages_name ON storages(ifnull(remote_id, 0), name COLLATE NOCASE);
CREATE INDEX storages_owner ON storages(owner_id);

-- 本机存储与远程服务器在同一命名空间（spec §7），不能重名
CREATE TRIGGER storages_name_vs_remote_ins BEFORE INSERT ON storages
WHEN NEW.remote_id IS NULL AND EXISTS (SELECT 1 FROM remotes WHERE name = NEW.name COLLATE NOCASE)
BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: namespace name'); END;
CREATE TRIGGER storages_name_vs_remote_upd BEFORE UPDATE OF name, remote_id ON storages
WHEN NEW.remote_id IS NULL AND EXISTS (SELECT 1 FROM remotes WHERE name = NEW.name COLLATE NOCASE)
BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: namespace name'); END;
CREATE TRIGGER remotes_name_vs_storage_ins BEFORE INSERT ON remotes
WHEN EXISTS (SELECT 1 FROM storages WHERE remote_id IS NULL AND name = NEW.name COLLATE NOCASE)
BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: namespace name'); END;
CREATE TRIGGER remotes_name_vs_storage_upd BEFORE UPDATE OF name ON remotes
WHEN EXISTS (SELECT 1 FROM storages WHERE remote_id IS NULL AND name = NEW.name COLLATE NOCASE)
BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: namespace name'); END;

-- 账号的存储授权（spec §10.3）：对某个存储（可限定子目录）授予 read / write / delete / manage
CREATE TABLE grants (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    storage_id INTEGER NOT NULL REFERENCES storages(id) ON DELETE CASCADE,
    path       TEXT    NOT NULL DEFAULT '/',             -- 存储内路径（相对存储根），"/" 表示整个存储
    perm       TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (user_id, storage_id, path)
);
CREATE INDEX grants_storage ON grants(storage_id);

-- 挂载（spec §9）
CREATE TABLE mounts (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL DEFAULT '',
    kind       TEXT    NOT NULL DEFAULT 'disk',          -- disk（虚拟盘）/ placeholder（系统级占位）/ webdav
    source     TEXT    NOT NULL,                         -- 统一命名空间路径
    mountpoint TEXT    NOT NULL,
    cache_mode TEXT    NOT NULL DEFAULT 'full',          -- off / writes / full
    read_only  INTEGER NOT NULL DEFAULT 0,
    enabled    INTEGER NOT NULL DEFAULT 1,               -- 守护进程启动时自动恢复
    options    TEXT    NOT NULL DEFAULT '{}',
    status     TEXT    NOT NULL DEFAULT 'stopped',
    status_msg TEXT    NOT NULL DEFAULT '',
    created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX mounts_point ON mounts(mountpoint);

-- 定时任务（spec §17）
CREATE TABLE jobs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id     INTEGER REFERENCES users(id) ON DELETE CASCADE,
    token_id    INTEGER REFERENCES mcp_tokens(id) ON DELETE SET NULL, -- 由 MCP 令牌创建时记录
    name        TEXT    NOT NULL DEFAULT '',
    kind        TEXT    NOT NULL,                        -- copy / sync / backup / upload
    spec        TEXT    NOT NULL DEFAULT '{}',           -- 源、目标、过滤、保留策略等 JSON
    schedule    TEXT    NOT NULL,                        -- cron 5 段，或 @every 1h
    timezone    TEXT    NOT NULL DEFAULT '',
    enabled     INTEGER NOT NULL DEFAULT 1,
    source      TEXT    NOT NULL DEFAULT 'local',
    last_run_at INTEGER NOT NULL DEFAULT 0,
    next_run_at INTEGER NOT NULL DEFAULT 0,
    last_state  TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
CREATE INDEX jobs_user ON jobs(user_id);

-- 传输任务（spec §8.2）
CREATE TABLE tasks (
    id            TEXT    PRIMARY KEY,                   -- ULID
    user_id       INTEGER REFERENCES users(id) ON DELETE CASCADE,
    token_id      INTEGER NOT NULL DEFAULT 0,
    source        TEXT    NOT NULL DEFAULT 'local',
    job_id        INTEGER REFERENCES jobs(id) ON DELETE SET NULL,
    kind          TEXT    NOT NULL,
    spec          TEXT    NOT NULL DEFAULT '{}',         -- engine.TaskSpec JSON
    state         TEXT    NOT NULL DEFAULT 'queued',     -- queued / running / done / failed / canceled
    error         TEXT    NOT NULL DEFAULT '',
    files_total   INTEGER NOT NULL DEFAULT 0,
    files_done    INTEGER NOT NULL DEFAULT 0,
    files_skipped INTEGER NOT NULL DEFAULT 0,
    files_failed  INTEGER NOT NULL DEFAULT 0,
    bytes_total   INTEGER NOT NULL DEFAULT 0,
    bytes_done    INTEGER NOT NULL DEFAULT 0,
    failures      TEXT    NOT NULL DEFAULT '[]',         -- [{path, error}]
    checkpoint    TEXT    NOT NULL DEFAULT '{}',         -- 断点信息（已完成文件、分片上传会话等）
    created_at    INTEGER NOT NULL,
    started_at    INTEGER NOT NULL DEFAULT 0,
    finished_at   INTEGER NOT NULL DEFAULT 0,
    updated_at    INTEGER NOT NULL
);
CREATE INDEX tasks_user_state ON tasks(user_id, state);
CREATE INDEX tasks_state ON tasks(state);
CREATE INDEX tasks_job ON tasks(job_id);

-- 定时任务的每次运行
CREATE TABLE job_runs (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    job_id        INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
    task_id       TEXT    NOT NULL DEFAULT '',
    trigger_kind  TEXT    NOT NULL DEFAULT 'schedule',   -- schedule / manual
    state         TEXT    NOT NULL DEFAULT 'running',
    files         INTEGER NOT NULL DEFAULT 0,
    bytes         INTEGER NOT NULL DEFAULT 0,
    files_failed  INTEGER NOT NULL DEFAULT 0,
    failures      TEXT    NOT NULL DEFAULT '[]',
    error         TEXT    NOT NULL DEFAULT '',
    started_at    INTEGER NOT NULL,
    finished_at   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX job_runs_job ON job_runs(job_id, id);

-- 断点续传上传会话（spec §15 /api/v1/uploads）
CREATE TABLE uploads (
    id          TEXT    PRIMARY KEY,
    user_id     INTEGER REFERENCES users(id) ON DELETE CASCADE,
    token_id    INTEGER NOT NULL DEFAULT 0,
    source      TEXT    NOT NULL DEFAULT 'local',
    path        TEXT    NOT NULL,                        -- 目标统一路径
    size        INTEGER NOT NULL DEFAULT -1,
    received    INTEGER NOT NULL DEFAULT 0,              -- 已接收的连续字节数
    conflict    TEXT    NOT NULL DEFAULT 'error',
    mime        TEXT    NOT NULL DEFAULT '',
    mod_time    INTEGER NOT NULL DEFAULT 0,
    spool_path  TEXT    NOT NULL DEFAULT '',
    state       TEXT    NOT NULL DEFAULT '{}',           -- 驱动分片上传会话、已完成分片、增量哈希状态等
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL
);
CREATE INDEX uploads_user ON uploads(user_id);
CREATE INDEX uploads_expires ON uploads(expires_at);

-- 回收站（spec §8.3）
CREATE TABLE trash (
    id           TEXT    PRIMARY KEY,
    storage_id   INTEGER NOT NULL REFERENCES storages(id) ON DELETE CASCADE,
    path         TEXT    NOT NULL,                       -- 原路径（相对存储根）
    is_dir       INTEGER NOT NULL DEFAULT 0,
    size         INTEGER NOT NULL DEFAULT 0,
    method       TEXT    NOT NULL,                       -- native / move / copy
    ref          TEXT    NOT NULL DEFAULT '',            -- native：驱动回收站 ID；move/copy：.lemuni-trash 下的位置
    deleted_by   INTEGER REFERENCES users(id) ON DELETE SET NULL,
    deleted_name TEXT    NOT NULL DEFAULT '',
    token_id     INTEGER NOT NULL DEFAULT 0,
    source       TEXT    NOT NULL DEFAULT 'local',
    deleted_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL DEFAULT 0              -- 0 = 不自动清空
);
CREATE INDEX trash_storage ON trash(storage_id, deleted_at);
CREATE INDEX trash_expires ON trash(expires_at);

-- 审计（spec §12.6）
CREATE TABLE audit (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    at          INTEGER NOT NULL,
    user_id     INTEGER NOT NULL DEFAULT 0,              -- 0 = 本机所有者 / 系统（不设外键：账号删除后审计保留）
    username    TEXT    NOT NULL DEFAULT '',
    token_id    INTEGER NOT NULL DEFAULT 0,
    source      TEXT    NOT NULL DEFAULT '',             -- local / web / client / mcp / job / system
    action      TEXT    NOT NULL,                        -- 如 auth.login、fs.write、storage.add
    path        TEXT    NOT NULL DEFAULT '',
    path2       TEXT    NOT NULL DEFAULT '',             -- 移动 / 复制的目标
    size        INTEGER NOT NULL DEFAULT 0,
    ok          INTEGER NOT NULL DEFAULT 1,
    error       TEXT    NOT NULL DEFAULT '',
    ip          TEXT    NOT NULL DEFAULT '',
    detail      TEXT    NOT NULL DEFAULT '{}'
);
CREATE INDEX audit_at ON audit(at);
CREATE INDEX audit_user ON audit(user_id, id);
CREATE INDEX audit_action ON audit(action, id);

-- 设置（键值，值为 JSON）
CREATE TABLE settings (
    key        TEXT    PRIMARY KEY,
    value      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL
);

-- 进行中的交互授权（扫码、设备码，spec §6）
CREATE TABLE auth_sessions_pending (
    id         TEXT    PRIMARY KEY,
    user_id    INTEGER REFERENCES users(id) ON DELETE CASCADE,
    token_id   INTEGER NOT NULL DEFAULT 0,
    storage_id INTEGER REFERENCES storages(id) ON DELETE CASCADE, -- NULL = 添加前
    driver     TEXT    NOT NULL,
    data       TEXT    NOT NULL DEFAULT '',              -- 加密：配置、授权结果等
    step       TEXT    NOT NULL DEFAULT '{}',            -- 当前 vfs.AuthStep JSON（不含凭据）
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);
CREATE INDEX auth_sessions_pending_expires ON auth_sessions_pending(expires_at);
