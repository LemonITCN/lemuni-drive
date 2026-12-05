package transfer

import "context"

// PurgeSharePasswords 立即执行一次「清除结束超过 7 天的提取码」（测试用）。
func (m *Manager) PurgeSharePasswords(ctx context.Context) { m.purgeSharePasswords(ctx) }
