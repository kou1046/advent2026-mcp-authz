-- 関係（owner / viewer / editor）は OpenFGA が持つ。ここは id でメモ本体を出し入れするだけ。
-- 「誰が読めるか」は Search（OpenFGA の ListObjects）が id の一覧で答え、その id をここに渡す。

-- name: GetNote :one
-- read_note（id あり）：その1件。
SELECT id, title, body, created_at
FROM notes
WHERE id = $1;

-- name: ListNotesByIDs :many
-- read_note（id なし）：Search が返した id のメモだけを、作った順に並べる。
SELECT id, title, body, created_at
FROM notes
WHERE id = ANY($1::text[])
ORDER BY created_at;

-- name: CreateNote :one
-- write_note（id なし＝作成）：新しい id を振って保存する。持ち主の記録は OpenFGA 側（owner タプル）。
INSERT INTO notes (id, title, body)
VALUES ('n' || nextval('note_seq'), $1, $2)
RETURNING id, title, body, created_at;

-- name: UpdateNote :one
-- write_note（id あり＝書き換え）：本体を書き換える。無い id なら 0 行。
UPDATE notes
SET title = $2, body = $3
WHERE id = $1
RETURNING id, title, body, created_at;

-- name: DeleteNote :execrows
-- delete_note：id で消す。無い id なら 0 行。
DELETE FROM notes
WHERE id = $1;
