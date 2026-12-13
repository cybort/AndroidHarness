package collab

import "errors"

// CheckDispatch checks live dispatch separately from replay so historical
// reservations in older journals still load. An operator requeue does not
// revive an invocation that was already waiting when its task was cancelled.
func (j *Journal) CheckDispatch(m Envelope) error {
	if m.TaskID == "" {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if t, ok := j.room.tasks[m.TaskID]; !ok || t.State == Cancelled {
		return errors.New("linked task is unavailable or cancelled")
	}
	for i := len(j.data.Operations) - 1; i >= 0; i-- {
		o := j.data.Operations[i]
		if o.Kind == "cancel_task" && o.TaskID == m.TaskID {
			return errors.New("linked task was cancelled after this request; send a new request")
		}
		if o.Kind == "send" && o.Message != nil && o.Message.ID == m.ID {
			return nil
		}
	}
	return errors.New("linked request unavailable")
}
