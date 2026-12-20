-- メモ本体のテーブル。持ち主や共有先（関係）は OpenFGA が持つので、ここは id で引くだけ。
-- Postgres の起動時に流し（docker-entrypoint-initdb.d）、sqlc もこのファイルを読む。
CREATE TABLE notes (
  id         text PRIMARY KEY,
  title      text NOT NULL,
  body       text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- メモの ID（n1、n2、…）を振るための連番。
-- この回は共有するメモを1枚だけ作るので、記事の図（note:n2）に合わせて n2 から振る。
CREATE SEQUENCE note_seq START WITH 2;
