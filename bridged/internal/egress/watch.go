package egress

import (
	"context"
	"time"
)

// watch probes the address in use and moves the inbox off it when it is dead: every probe through it failed for
// Timings.Dead, and one through the other address works. When both fail it is our own network, or everything: nothing
// moves. An address that comes back is not returned to: that would only be one more break.
func (f *Forwarder) watch() {
	t := f.opts.Timings
	var failing time.Time // since when every probe failed; zero while the address works
	var bothSaid bool
	for next := 0; ; next++ {
		if !sleep(f.ctx, t.Busy) {
			return
		}
		u, _ := f.current()
		start := time.Now()
		if failing.IsZero() {
			select {
			case <-f.ctx.Done():
				return
			case <-f.kick:
			case <-time.After(t.Idle - t.Busy):
				if f.workedSince(start) {
					continue // a client's own connection just went through: no need to ask
				}
			}
			start = time.Now()
			// One host is enough while it answers.
			if f.probe(u, f.opts.Probes[next%len(f.opts.Probes)]) == nil {
				continue
			}
		}
		due := !failing.IsZero() && start.Sub(failing) >= t.Dead && f.mayMove()
		other := make(chan error, 1)
		if due {
			// At the same time: our own network back from an outage must not look like only this address being dead.
			go func() { other <- f.probe(f.other(u), f.opts.Probes...) }()
		}
		err := f.probe(u, f.opts.Probes...)
		since := start
		if !failing.IsZero() {
			since = failing
		}
		switch {
		case f.ctx.Err() != nil:
			return
		case err == nil || f.workedSince(since):
			if !failing.IsZero() {
				f.log.Info().Str("using", u.name).Msg("The proxy address in use works again")
			}
			failing, bothSaid = time.Time{}, false
		case failing.IsZero():
			failing = start
			f.log.Warn().Str("using", u.name).Str("reason", reason(err)).Msg("The proxy address in use does not work")
		case due:
			if oerr := <-other; oerr == nil {
				f.move(f.other(u), reason(err))
				failing, bothSaid = time.Time{}, false
			} else if !bothSaid {
				bothSaid = true
				f.log.Warn().Str("using", u.name).Str("reason", reason(err)).Str("other_reason", reason(oerr)).
					Msg("Neither proxy address works: staying on this one")
			}
		}
	}
}

// probe asks an address for a connection to each host at once, sends nothing through it, and closes it. nil when one
// worked, else the last failure.
func (f *Forwarder) probe(u *upstream, hosts ...string) error {
	ctx, cancel := context.WithTimeout(f.ctx, f.opts.Timings.Probe)
	defer cancel()
	results := make(chan error, len(hosts))
	for _, h := range hosts {
		go func() {
			c, err := u.dial(ctx, h)
			if err == nil {
				_ = c.Close()
			}
			results <- err
		}()
	}
	var err error
	for range hosts {
		if err = <-results; err == nil {
			return nil
		}
	}
	return err
}

func (f *Forwarder) workedSince(t time.Time) bool { return f.worked.Load() >= t.UnixNano() }

// mayMove: not more than one move per Timings.Stay.
func (f *Forwarder) mayMove() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return time.Since(f.moved) >= f.opts.Timings.Stay
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
