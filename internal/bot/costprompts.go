package bot

import (
	"context"
	"strconv"
	"strings"
	"time"

	tele "gopkg.in/telebot.v4"

	"familyhub/internal/appointments"
	"familyhub/internal/model"
)

// Recording what a one-off visit cost is a two-step conversation: some time
// after the appointment started, the bot asks in the notify chat, and the
// amount arrives as a *reply* to that question.
//
// Reply — not a button-armed "your next message is the value" flow like field
// edits use. Those are private-chat only, because in a group the next message
// can be anyone's about anything. A reply names its target message explicitly,
// and Telegram delivers replies to the bot's own messages even in groups with
// privacy mode on, so the group (where the family actually talks) keeps working.
//
// The link between prompt and appointment lives in the DB
// (appointments.cost_prompt_msg_id), not in memory: deploys are frequent, and
// the prompt message stays in the chat long after the process that sent it.

// costPromptLookback bounds how far back the prompt sweep reaches. Without it
// the first tick after this feature ships would ask about every appointment in
// the history; with it, only genuinely recent visits get a question.
const costPromptLookback = 24 * time.Hour

// RunCostPrompts ticks once a minute and asks for the cost of appointments
// whose start is at least CostPromptDelayMin minutes in the past. It blocks
// until ctx is done; meant to run in its own goroutine.
func (b *Bot) RunCostPrompts(ctx context.Context) {
	if b.cfg.NotifyChat == 0 || b.cfg.CostPromptDelayMin < 0 {
		b.logger.Info("bot: cost prompts disabled",
			"notify_chat", b.cfg.NotifyChat,
			"cost_prompt_delay_min", b.cfg.CostPromptDelayMin)
		return
	}
	b.logger.Info("bot: cost prompts started",
		"notify_chat", b.cfg.NotifyChat,
		"cost_prompt_delay_min", b.cfg.CostPromptDelayMin)

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.sendDueCostPrompts(b.now())
		}
	}
}

func (b *Bot) sendDueCostPrompts(now time.Time) {
	until := now.Add(-time.Duration(b.cfg.CostPromptDelayMin) * time.Minute)
	notBefore := now.Add(-costPromptLookback)

	items, err := b.store.AppointmentsAwaitingCost(
		notBefore.Format(model.LocalDatetime), until.Format(model.LocalDatetime))
	if err != nil {
		b.logger.Error("bot: cost prompt query", "err", err)
		return
	}
	for _, a := range items {
		msg, err := b.sendToGroup(costPromptText(b.formatAppt(a)), costPromptMarkup(a.ID), tele.ModeHTML)
		if err != nil {
			b.logger.Error("bot: send cost prompt", "err", err, "id", a.ID)
			continue // no msg id stored — the next tick tries again
		}
		if msg == nil {
			continue // no notify chat: nothing was asked, so nothing to remember
		}
		// Store the message id before anything else can happen to it: this is
		// also the "already asked" flag, so a failure here would mean asking
		// again next minute.
		if err := b.store.SetAppointmentCostPrompt(a.ID, int64(msg.ID)); err != nil {
			b.logger.Error("bot: store cost prompt id", "err", err, "id", a.ID)
		}
	}
}

func costPromptText(appt string) string {
	return appt + "\n\n💸 Скільки коштувало? Відповідай на це повідомлення сумою (напр. 800)."
}

func costPromptMarkup(apptID int64) *tele.ReplyMarkup {
	m := &tele.ReplyMarkup{}
	id := strconv.FormatInt(apptID, 10)
	m.Inline(m.Row(
		m.Data("Без суми", "appt_cost", "skip:"+id),
		m.Data("✗ Скасовано", "appt_cost", "cancel:"+id),
	))
	return m
}

// onCostButton closes the prompt without an amount. cost stays NULL either way
// — "nobody wrote it down" and "it was free" are different things, and 0 is
// reserved for the latter.
//
// "skip" is a visit that happened and nobody knows the price. "cancel" is one
// that never happened: the prompt is the first moment anyone is asked about a
// visit after its time, so it is where a cancellation the bot never heard
// about gets recorded. /list cannot do it — it only shows what is still ahead.
func (b *Bot) onCostButton(c tele.Context) error {
	action, arg := splitData(c.Data())
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		_ = c.Respond()
		return nil
	}
	a, err := b.store.GetAppointment(id)
	if err != nil {
		_ = c.Respond()
		return c.Edit("Запис не знайдено.", b.appMarkup())
	}
	if action != "cancel" {
		_ = c.Respond()
		return c.Edit(b.formatAppt(a)+"\n\nБез суми.", b.appMarkup(), tele.ModeHTML)
	}
	if err := b.store.SetAppointmentStatus(id, model.ApptStatusCancelled); err != nil {
		b.logger.Error("bot: cancel appointment from cost prompt", "err", err, "id", id)
		return c.Respond(&tele.CallbackResponse{Text: "Не вдалося скасувати 😕", ShowAlert: true})
	}
	_ = c.Respond()
	// The prompt already sits in the group, so editing it is the announcement;
	// a second "візит скасовано" message would say the same thing twice.
	return c.Edit(b.groupCancelText(c, a), b.appMarkup(), tele.ModeHTML)
}

// costReply handles a reply to a cost prompt. It reports whether the message
// was one: anything else falls through to the normal text handling.
func (b *Bot) costReply(c tele.Context) (bool, error) {
	msg := c.Message()
	if msg == nil || msg.ReplyTo == nil {
		return false, nil
	}
	a, err := b.store.AppointmentByCostPrompt(int64(msg.ReplyTo.ID))
	if err != nil {
		return false, nil // a reply to some other message of ours
	}

	amount, ok := parseAmount(msg.Text)
	if !ok {
		return true, c.Reply("Не зрозумів суму. Напиши просто число, напр. 800 (або 0, якщо безкоштовно).")
	}
	if err := b.store.SetAppointmentCost(a.ID, amount); err != nil {
		b.logger.Error("bot: set appointment cost", "err", err, "id", a.ID)
		return true, c.Reply("Не вдалося зберегти 😕")
	}

	// Fold the amount into the prompt itself and drop its button, so the
	// question visibly stops being open.
	a.Cost = &amount
	if _, err := b.b.Edit(
		tele.StoredMessage{MessageID: strconv.Itoa(msg.ReplyTo.ID), ChatID: msg.Chat.ID},
		b.formatAppt(a), b.appMarkup(), tele.ModeHTML,
	); err != nil {
		b.logger.Warn("bot: edit cost prompt", "err", err, "id", a.ID)
	}
	return true, c.Reply("✅ Записав " + money(amount))
}

var _ appointments.CostPromptCloser = (*Bot)(nil)

// CloseCostPrompt folds an amount that arrived through the web or the Mini App
// into the prompt, the way a reply does, and drops its buttons. With showCost
// false the prompt only says the amount is in: the whole point of a quiet save
// is that the group does not learn it.
func (b *Bot) CloseCostPrompt(a model.Appointment, showCost bool) error {
	if b.cfg.NotifyChat == 0 || a.CostPromptMsgID == nil {
		return nil
	}
	text := b.formatAppt(a)
	if !showCost {
		a.Cost = nil
		text = b.formatAppt(a) + "\n\n💸 Суму записано."
	}
	_, err := b.b.Edit(
		tele.StoredMessage{MessageID: strconv.FormatInt(*a.CostPromptMsgID, 10), ChatID: b.cfg.NotifyChat},
		text, b.appMarkup(), tele.ModeHTML,
	)
	return err
}

// parseAmount reads the shapes a person actually types: "800", "800 грн",
// "1 200", "1200,50". Negative amounts are rejected; 0 is allowed and means
// free.
func parseAmount(s string) (float64, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, suffix := range []string{"грн", "₴", "uah", "гривень", "гривні"} {
		s = strings.TrimSpace(strings.TrimSuffix(s, suffix))
	}
	s = strings.NewReplacer(" ", "", " ", "", ",", ".").Replace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}
