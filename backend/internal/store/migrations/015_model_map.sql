-- 分组可以给上游的模型起别名:客户端用别名请求,转发时换成上游真正的模型名。
ALTER TABLE upstreams ADD COLUMN model_map JSONB NOT NULL DEFAULT '{}';
