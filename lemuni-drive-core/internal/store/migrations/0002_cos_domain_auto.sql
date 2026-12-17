-- 腾讯云 COS「访问域名」的默认值由 tencentcos.cn 改为「自动」。新建存储时界面会把默认值一起提交，
-- 所以已存的 tencentcos.cn 是旧默认值，不是用户选的：去掉它，按「自动」处理。选过 myqcloud.com 的不动。
UPDATE storages SET config = json_remove(config, '$.domain')
WHERE driver IN ('cos', 'cos_account') AND json_valid(config) AND json_extract(config, '$.domain') = 'tencentcos.cn';
