package dispatcher

import (
	"context"
	"time"
)

func (d *Dispatcher) deliverReplies(ctx context.Context) {
	if d.reply == nil && d.scopedReply == nil {
		return
	}
	items, err := d.store.PendingReplies(ctx, time.Now().Unix())
	if err != nil {
		d.logger.Error("load pending replies", "error", err)
		return
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		if item.Route != "" && d.scopedReply == nil || item.Route == "" && d.reply == nil {
			continue
		}
		replyCtx, cancel := context.WithTimeout(ctx, 22*time.Second)
		if item.Route != "" {
			err = d.scopedReply(replyCtx, item.Route, item.MessageID, item.TaskID, item.Answer)
		} else {
			err = d.reply(replyCtx, item.MessageID, item.TaskID, item.Answer)
		}
		cancel()
		persist, done := context.WithTimeout(context.Background(), 5*time.Second)
		recordErr := d.store.RecordReplyAttempt(persist, item.TaskID, err == nil, time.Now().Unix())
		done()
		if recordErr != nil {
			d.logger.Error("persist reply delivery", "task_id", item.TaskID, "error", recordErr)
		}
		if err != nil {
			d.logger.Warn("Feishu reply pending retry", "task_id", item.TaskID, "error", err)
		} else {
			d.logger.Info("Feishu task reply delivered", "task_id", item.TaskID)
		}
	}
}
