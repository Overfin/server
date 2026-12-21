package store

import "context"

// TMDB's data fetched before its token was removed is never kept after
// (SECURITY.md rule 80). ForgetTMDB counts its calls (tmdbForgets) under
// tmdbMu, held to write while it deletes. A keeper takes the count with
// StampTMDB before it takes its source, and each write of TMDB's data
// checks it under tmdbMu held to read: work stamped before a removal
// writes nothing after it. Work not stamped (tests, one-off writes) isn't
// checked.

type tmdbStampKey struct{}

// StampTMDB returns ctx carrying the count of TMDB removals now. Take it
// before the TMDB source: TMDB's data fetched under it is then dropped by
// the writes, should the token be removed meanwhile.
func (s *Store) StampTMDB(ctx context.Context) context.Context {
	s.tmdbMu.RLock()
	defer s.tmdbMu.RUnlock()
	return context.WithValue(ctx, tmdbStampKey{}, s.tmdbForgets)
}

// tmdbWrite is taken by every write of TMDB's data, done called after it.
// ok is false, and nothing is to be written, when ctx was stamped before a
// removal since. It never nests: a write of TMDB's data doesn't call
// another one.
func (s *Store) tmdbWrite(ctx context.Context) (done func(), ok bool) {
	s.tmdbMu.RLock()
	if n, stamped := ctx.Value(tmdbStampKey{}).(uint64); stamped && n != s.tmdbForgets {
		s.tmdbMu.RUnlock()
		return nil, false
	}
	return s.tmdbMu.RUnlock, true
}
