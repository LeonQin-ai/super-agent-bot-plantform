package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

type Reply struct {
	TaskID, Route, MessageID, Answer string
}

// enqueueReply is called inside the task's terminal-state transaction.
func enqueueReply(ctx context.Context, tx *sql.Tx, taskID string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO reply_delivery(task_id)
SELECT id FROM tasks WHERE id=? AND state IN ('COMPLETED','FAILED')
AND CASE WHEN json_valid(payload) THEN json_extract(payload,'$.source')='feishu'
AND length(coalesce(json_extract(payload,'$.message_id'),''))>0 ELSE false END
ON CONFLICT(task_id) DO NOTHING`, taskID)
	return err
}

func (s *SQLite) PendingReplies(ctx context.Context, now int64) ([]Reply, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.payload,t.result FROM tasks t
JOIN reply_delivery r ON r.task_id=t.id
WHERE r.delivered=0 AND r.next_attempt<=? AND t.state IN ('COMPLETED','FAILED') AND json_valid(t.payload)
AND json_extract(t.payload,'$.source')='feishu'
AND length(coalesce(json_extract(t.payload,'$.message_id'),''))>0
ORDER BY t.updated_at,t.id LIMIT 10`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Reply, 0)
	for rows.Next() {
		var item Reply
		var payload string
		if err := rows.Scan(&item.TaskID, &payload, &item.Answer); err != nil {
			return nil, err
		}
		var p struct {
			Route     string `json:"feishu_route"`
			MessageID string `json:"message_id"`
		}
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return nil, err
		}
		item.Route, item.MessageID = p.Route, p.MessageID
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *SQLite) RecordReplyAttempt(ctx context.Context, taskID string, delivered bool, now int64) error {
	// Retry after 30s, 60s, 120s, ... capped at 30 minutes. Keep the original
	// task ID as the Feishu idempotency key for every delivery attempt.
	_, err := s.db.ExecContext(ctx, `INSERT INTO reply_delivery(task_id,attempts,next_attempt,delivered)
VALUES(?,1,?+30,?) ON CONFLICT(task_id) DO UPDATE SET
attempts=reply_delivery.attempts+1,
next_attempt=?+min(1800,30*(1 << min(reply_delivery.attempts,6))),
delivered=excluded.delivered WHERE reply_delivery.delivered=0`, taskID, now, delivered, now)
	return err
}
