package notify

import (
	"strings"
	"testing"
	"time"
)

func TestFailureMessage(t *testing.T) {
	msg := FailureMessage(Failure{
		Name: "Hagezi <Pro>", Error: "сервер ответил 502 Bad Gateway",
		Retries: []time.Duration{time.Minute, 5 * time.Minute, 10 * time.Minute}, Next: 6 * time.Hour,
	})
	for _, want := range []string{
		"<b>Hagezi &lt;Pro&gt;</b>: не удаётся обновить",
		"повторы через 1, 5 и 10 минут тоже",
		"через 6 часов",
		"Ошибка: сервер ответил 502 Bad Gateway",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message lacks %q:\n%s", want, msg)
		}
	}
	if got := RecoveredMessage("Twitch"); !strings.Contains(got, "<b>Twitch</b> снова обновляется") {
		t.Fatal(got)
	}
	for d, want := range map[time.Duration]string{
		30 * time.Second: "минуту", time.Minute: "1 минуту", 2 * time.Minute: "2 минуты", 21 * time.Minute: "21 минуту",
		time.Hour: "1 час", 3 * time.Hour: "3 часа", 72 * time.Hour: "3 дня",
	} {
		if got := span(d); got != want {
			t.Errorf("span(%v) = %q, want %q", d, got, want)
		}
	}
}
