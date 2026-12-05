package sharelink

// CacheCount 返回某账号（u<ID>）的会话缓存数（测试用）。
func (s *Service) CacheCount(acct string) int { return s.cache.count(acct) }
