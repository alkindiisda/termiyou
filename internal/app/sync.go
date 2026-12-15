package app

import (
	"context"
	"log"
	"os"
	"time"
)

// syncLoop checks for changes made by other instances that share the same
// storage, every interval, until Close.
func (s *Server) syncLoop(interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.syncOnce()
		}
	}
}

// refreshIndex picks up accounts created, disabled or deleted by other
// instances before a login or sign-up looks at the list. A failure is logged
// and the cached list is used.
func (s *Server) refreshIndex() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.index.Refresh(ctx); err != nil {
		log.Printf("refresh accounts: %v", err)
	}
}

// syncOnce refreshes the account list, closes the runtime of accounts that
// were disabled or deleted elsewhere, and refreshes every open vault.
func (s *Server) syncOnce() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.index.Refresh(ctx); err != nil {
		log.Printf("sync accounts: %v", err)
		return err
	}
	s.mu.Lock()
	online := make([]*account, 0, len(s.running))
	for _, a := range s.running {
		online = append(online, a)
	}
	s.mu.Unlock()
	var first error
	for _, a := range online {
		u, ok := s.index.ByID(a.id)
		if !ok || u.Disabled {
			log.Printf("account %s was disabled or deleted by another instance, closing its sessions", a.email)
			s.dropUser(a.id)
			if !ok && s.remoteRec() != nil && a.recDir != "" {
				// The recordings cache of a deleted account is useless now.
				_ = os.RemoveAll(a.recDir)
			}
			continue
		}
		if _, err := a.store.Refresh(ctx); err != nil {
			log.Printf("sync vault of %s: %v", a.email, err)
			if first == nil {
				first = err
			}
		}
	}
	return first
}
