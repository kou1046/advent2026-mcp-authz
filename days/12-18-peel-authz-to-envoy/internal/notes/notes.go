// Package notes はメモ本体の保存先をまとめる。
// Day 16 は関係（owner / viewer / editor）を OpenFGA に持たせるので、ここは id で本体を出し入れするだけ。
// 「誰が読めるか」は PDP（裏は OpenFGA の ListObjects）が id の一覧で答え、その id をここに渡す。
// SQL は db/query.sql に書き、sqlc が作った internal/notes/db のコードで叩く。
package notes

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kou1046/advent2026-mcp-authz/days/12-18-peel-authz-to-envoy/internal/notes/db"
)

// ErrNotFound は、メモがないこと。
var ErrNotFound = errors.New("note not found")

type Note struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

type Store interface {
	Get(ctx context.Context, id string) (Note, error)
	ListByIDs(ctx context.Context, ids []string) ([]Note, error)
	Create(ctx context.Context, title, body string) (Note, error)
	Update(ctx context.Context, id, title, body string) (Note, error)
	Delete(ctx context.Context, id string) error
}

// Postgres は Postgres にメモ本体を置く Store。
type Postgres struct {
	q *db.Queries
}

func NewPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	return &Postgres{q: db.New(pool)}, nil
}

func (p *Postgres) Get(ctx context.Context, id string) (Note, error) {
	r, err := p.q.GetNote(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Note{}, ErrNotFound
	}
	if err != nil {
		return Note{}, err
	}
	return fromRow(r), nil
}

// ListByIDs は、Search が返した id のメモだけを作った順に返す。id が空なら空の一覧。
func (p *Postgres) ListByIDs(ctx context.Context, ids []string) ([]Note, error) {
	if len(ids) == 0 {
		return []Note{}, nil
	}
	rows, err := p.q.ListNotesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	list := make([]Note, 0, len(rows))
	for _, r := range rows {
		list = append(list, fromRow(r))
	}
	return list, nil
}

func (p *Postgres) Create(ctx context.Context, title, body string) (Note, error) {
	r, err := p.q.CreateNote(ctx, db.CreateNoteParams{Title: title, Body: body})
	if err != nil {
		return Note{}, err
	}
	return fromRow(r), nil
}

// Update は本体を書き換える。無い id なら ErrNotFound。
func (p *Postgres) Update(ctx context.Context, id, title, body string) (Note, error) {
	r, err := p.q.UpdateNote(ctx, db.UpdateNoteParams{ID: id, Title: title, Body: body})
	if errors.Is(err, pgx.ErrNoRows) {
		return Note{}, ErrNotFound
	}
	if err != nil {
		return Note{}, err
	}
	return fromRow(r), nil
}

// Delete は id で消す。消す行が無ければ ErrNotFound。
func (p *Postgres) Delete(ctx context.Context, id string) error {
	n, err := p.q.DeleteNote(ctx, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func fromRow(r db.Note) Note {
	return Note{
		ID:        r.ID,
		Title:     r.Title,
		Body:      r.Body,
		CreatedAt: r.CreatedAt.Time.UTC(),
	}
}
