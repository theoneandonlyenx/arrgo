package indexer

import "time"

const DefaultSearchTimeout = defaultSearchTimeout

func (m *Manager) SetSearchTimeout(d time.Duration) { m.timeout = d }
