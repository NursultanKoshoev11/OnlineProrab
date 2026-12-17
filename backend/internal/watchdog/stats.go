package watchdog

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Stats is the business picture: who is using the thing, and how much. It is
// what the owner actually opens the chat for between incidents.
type Stats struct {
	UsersTotal    int64
	UsersDay      int64
	UsersWeek     int64
	ProjectsLive  int64
	ProjectsWeek  int64
	ExpensesDay   int64
	ExpensesWeek  int64
	SpentDay      float64
	SpentWeek     float64
	ActiveDay     int64
	ActiveWeek    int64
	SubsPaid      int64
	SubsTrial     int64
	SubsExpired   int64
	TicketsWeek   int64
	TicketsFailed int64
	PushIOS       int64
	PushAndroid   int64
	// Problems collects the queries that did not run, so a broken report
	// says so instead of quietly showing zeros.
	Problems []string
}

// CollectStats runs the report queries. A failing query costs its own line
// and nothing else: a half-broken report still beats no report during an
// incident.
func CollectStats(ctx context.Context, db Queryer) Stats {
	var s Stats
	if db == nil {
		s.Problems = append(s.Problems, "подключение к базе не настроено")
		return s
	}

	scalar := func(label, query string, dest any) {
		if err := db.QueryRow(ctx, query).Scan(dest); err != nil {
			s.Problems = append(s.Problems, fmt.Sprintf("%s: %v", label, err))
		}
	}

	scalar("пользователи", `SELECT count(*) FROM users`, &s.UsersTotal)
	scalar("пользователи за сутки",
		`SELECT count(*) FROM users WHERE created_at >= now() - interval '24 hours'`, &s.UsersDay)
	scalar("пользователи за неделю",
		`SELECT count(*) FROM users WHERE created_at >= now() - interval '7 days'`, &s.UsersWeek)

	scalar("объекты",
		`SELECT count(*) FROM projects WHERE deleted_at IS NULL AND status = 'active'`, &s.ProjectsLive)
	scalar("объекты за неделю",
		`SELECT count(*) FROM projects WHERE deleted_at IS NULL AND created_at >= now() - interval '7 days'`,
		&s.ProjectsWeek)

	scalar("расходы за сутки",
		`SELECT count(*) FROM cost_items WHERE deleted_at IS NULL AND created_at >= now() - interval '24 hours'`,
		&s.ExpensesDay)
	scalar("расходы за неделю",
		`SELECT count(*) FROM cost_items WHERE deleted_at IS NULL AND created_at >= now() - interval '7 days'`,
		&s.ExpensesWeek)
	scalar("сумма за сутки",
		`SELECT coalesce(sum(amount), 0)::float8 FROM cost_items
		 WHERE deleted_at IS NULL AND created_at >= now() - interval '24 hours'`, &s.SpentDay)
	scalar("сумма за неделю",
		`SELECT coalesce(sum(amount), 0)::float8 FROM cost_items
		 WHERE deleted_at IS NULL AND created_at >= now() - interval '7 days'`, &s.SpentWeek)

	scalar("активные за сутки",
		`SELECT count(DISTINCT created_by) FROM cost_items
		 WHERE created_by IS NOT NULL AND created_at >= now() - interval '24 hours'`, &s.ActiveDay)
	scalar("активные за неделю",
		`SELECT count(DISTINCT created_by) FROM cost_items
		 WHERE created_by IS NOT NULL AND created_at >= now() - interval '7 days'`, &s.ActiveWeek)

	scalar("платные подписки",
		`SELECT count(*) FROM account_subscriptions WHERE status = 'active' AND (current_period_end IS NULL OR current_period_end > now())`, &s.SubsPaid)
	scalar("пробные подписки",
		`SELECT count(*) FROM account_subscriptions WHERE status = 'trialing' AND trial_ends_at > now()`, &s.SubsTrial)
	scalar("истёкшие подписки",
		`SELECT count(*) FROM account_subscriptions WHERE status IN ('expired', 'canceled', 'past_due')
            OR (status='trialing' AND trial_ends_at <= now())
            OR (status='active' AND current_period_end <= now())`,
		&s.SubsExpired)

	scalar("регистрации iOS", `SELECT count(*) FROM push_tokens WHERE platform='ios' AND last_seen_at>=now()-interval '7 days'`, &s.PushIOS)
	scalar("регистрации Android", `SELECT count(*) FROM push_tokens WHERE platform='android' AND last_seen_at>=now()-interval '7 days'`, &s.PushAndroid)

	scalar("обращения за неделю",
		`SELECT count(*) FROM support_tickets WHERE created_at >= now() - interval '7 days'`, &s.TicketsWeek)
	// Only 'failed' counts: 'not_configured' means the channel was never set
	// up (WhatsApp is not), which is a decision rather than an incident, and
	// counting it would leave a warning standing in the report forever.
	scalar("недоставленные обращения",
		`SELECT count(*) FROM support_tickets WHERE delivery_status = 'failed'`, &s.TicketsFailed)

	return s
}

// Format renders the report for Telegram.
func (s Stats) Format(now time.Time) string {
	var b strings.Builder
	b.WriteString("📊 <b>Сводка STROY</b>\n")
	b.WriteString(now.Format("02.01.2006 15:04 MST"))
	b.WriteString("\n\n")

	fmt.Fprintf(&b, "<b>Люди</b>\nВсего: %d\nНовых за сутки: %d, за неделю: %d\n", s.UsersTotal, s.UsersDay, s.UsersWeek)
	fmt.Fprintf(&b, "Вносили расходы за сутки: %d, за неделю: %d\n\n", s.ActiveDay, s.ActiveWeek)

	fmt.Fprintf(&b, "<b>Объекты</b>\nАктивных: %d, создано за неделю: %d\n\n", s.ProjectsLive, s.ProjectsWeek)

	fmt.Fprintf(&b, "<b>Расходы</b>\nЗа сутки: %d записей на %s\n", s.ExpensesDay, money(s.SpentDay))
	fmt.Fprintf(&b, "За неделю: %d записей на %s\n\n", s.ExpensesWeek, money(s.SpentWeek))

	fmt.Fprintf(&b, "<b>Подписки</b>\nПлатных: %d, пробных: %d, закончившихся: %d\n\n",
		s.SubsPaid, s.SubsTrial, s.SubsExpired)

	fmt.Fprintf(&b, "<b>Регистрации push за 7 дней</b>\niOS %d · Android %d\n\n", s.PushIOS, s.PushAndroid)
	fmt.Fprintf(&b, "<b>Поддержка</b>\nОбращений за неделю: %d", s.TicketsWeek)
	if s.TicketsFailed > 0 {
		fmt.Fprintf(&b, "\n⚠️ Не доставлено: %d", s.TicketsFailed)
	}

	if len(s.Problems) > 0 {
		b.WriteString("\n\n⚠️ <b>Часть цифр не собралась</b>\n")
		b.WriteString(strings.Join(s.Problems, "\n"))
	}
	return b.String()
}

// money renders an amount in som with thousands separated by spaces.
func money(v float64) string {
	whole := fmt.Sprintf("%.0f", v)
	negative := strings.HasPrefix(whole, "-")
	whole = strings.TrimPrefix(whole, "-")

	var parts []string
	for len(whole) > 3 {
		parts = append([]string{whole[len(whole)-3:]}, parts...)
		whole = whole[:len(whole)-3]
	}
	parts = append([]string{whole}, parts...)

	out := strings.Join(parts, " ") + " сом"
	if negative {
		return "-" + out
	}
	return out
}
