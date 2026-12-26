package domain

import "time"

// JobFilter — фильтр журнала заданий печати.
//
// From включительно, To исключительно (printed_at >= From && printed_at < To).
// PrinterID == 0 — все принтеры. UserName — точное совпадение.
// Search — регистронезависимый поиск подстроки по документу или пользователю.
// Limit <= 0 в репозитории заменяется на значение по умолчанию.
type JobFilter struct {
	PrinterID int
	UserName  string
	Search    string
	Status    string
	From      *time.Time
	To        *time.Time
	Limit     int
	Offset    int
}

// JobsPage — страница журнала заданий.
type JobsPage struct {
	Items  []PrintJob
	Total  int64
	Limit  int
	Offset int
}
