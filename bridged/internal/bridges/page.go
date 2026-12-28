package bridges

import (
	"context"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"github.com/hachi-hq/hachi-inbox/bridged/internal/store"
)

// pageWait is how long a page of older messages waits for the network (the connector gives up after 15 s).
const pageWait = 12 * time.Second

// Page is a page of a chat's messages, oldest first (store.ListEvents). Where the store ends, the network goes on:
// older messages are fetched when a cursor asks for them, and hasMore is false only at the chat's own start. An error,
// never an empty page, when the network does not answer. b is nil for a chat whose network does not run, or is not to be asked.
func Page(ctx context.Context, st *store.Store, b *Bridge, room *store.Room, cursor *int64, after bool, limit int) ([]*store.Event, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, pageWait)
	defer cancel()
	for {
		evts, hasMore, err := st.ListEvents(ctx, room.ID, cursor, after, limit, false)
		if err != nil || hasMore || after || b == nil || (len(evts) == 0 && cursor == nil) {
			return evts, hasMore, err
		}
		o, err := b.older(ctx, room)
		if err != nil || o == nil || len(evts) > 0 {
			return evts, o != nil, err
		}
		if err = o.fetch(ctx); err != nil {
			// The history fill may have stored some while this waited.
			again, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer stop()
			if evts, _, listErr := st.ListEvents(again, room.ID, cursor, after, limit, false); listErr == nil && len(evts) > 0 {
				return evts, true, nil
			}
			return nil, false, err
		}
	}
}

// older is the history a chat still has on its network.
type older struct {
	b      *Bridge
	portal *bridgev2.Portal
	login  *bridgev2.UserLogin
	task   *database.BackfillTask
}

// older is nil when the network said there is no more. A task is also done when bridgev2 fetched its most batches: that
// is no end of the chat, and told apart by its count.
func (b *Bridge) older(ctx context.Context, room *store.Room) (*older, error) {
	portal, err := b.BR.GetExistingPortalByKey(ctx, networkid.PortalKey{ID: networkid.PortalID(room.PortalID), Receiver: networkid.UserLoginID(room.Receiver)})
	if err != nil || portal == nil {
		return nil, err
	}
	task, err := b.BR.DB.BackfillTask.GetNextForPortal(ctx, portal.PortalKey, true)
	if err != nil || task == nil {
		return nil, err
	}
	o := &older{b: b, portal: portal, login: b.Login(room.Receiver), task: task}
	if task.IsDone && !o.capped() {
		return nil, nil
	}
	return o, nil
}

func (o *older) capped() bool { return o.task.BatchCount >= o.b.BR.Config.Backfill.Queue.MaxBatches }

// fetch asks the network for one more batch and waits until it is stored.
func (o *older) fetch(ctx context.Context) error {
	if o.login == nil || !o.login.Client.IsLoggedIn() {
		return bridgev2.ErrNotLoggedIn
	}
	if o.capped() {
		// Room for this one batch, under the most, so that done after it is the network's word. The queue stays done.
		o.task.IsDone, o.task.QueueDone, o.task.BatchCount = false, true, o.b.BR.Config.Backfill.Queue.MaxBatches-2
		if err := o.b.BR.DB.BackfillTask.Update(ctx, o.task); err != nil {
			return err
		}
	}
	done := make(chan error, 1)
	go o.b.BR.WakeupBackfillQueue(&bridgev2.ManualBackfill{Source: o.login, Portal: o.portal, RequestCtx: ctx, DoneCallback: func(err error) {
		select {
		case done <- err:
		default:
		}
	}})
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
