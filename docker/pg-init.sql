-- 首次初始化数据卷时由官方镜像入口自动执行；再次启动不会重复运行。
-- 应用启动时也会幂等地 CREATE EXTENSION IF NOT EXISTS，这里提前装好可避免应用账号需要超级用户权限。
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS zhparser;

-- 中文全文检索配置：复合名词全部拆开 + 标点不作为词边界（例如「中文分词」会被完整索引）
CREATE TEXT SEARCH CONFIGURATION chinese (PARSER = zhparser);
ALTER TEXT SEARCH CONFIGURATION chinese ADD MAPPING FOR n,v,a,i,e,l WITH simple;
