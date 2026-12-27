# seqhunt: It is not guessing, but measuring.

seqhunt finds sqlc queries that cannot use an index, by asking a real PostgreSQL.

seqhuntはsqlc用に書かれたクエリの実行計画を調べ、インデックスが使われるか使われないかを判定するツールです。
testcontainersを使用して本番環境や試験環境を汚さずにテストできます。

## Requirements

- macOSまたはLinux
- Docker
- [sqlc](https://docs.sqlc.dev/)（設定ファイルはversion 2のみ対応）

## Getting started

**First: Get a tool**
```
go install github.com/takiren/seqhunt@latest
```

**Second: Write SQLs for sqlc**

**Third: Hunt**
```
seqhunt execute
seqhunt execute -i path/to/sqlc.yml -f json -o report.json
```

## Details

**Options**

| Option                    | Usage                                                                                                     |
| ------------------------- | --------------------------------------------------------------------------------------------------------- |
| -i, --input <file>        | sqlcの設定ファイル。指定しなければカレントディレクトリのsqlc.yaml、sqlc.yml、sqlc.jsonを探す              |
| -f, --format <fmt>        | 出力形式。markdown（デフォルト）、json、yaml                                                              |
| -o, --output <file>       | 出力先のファイル名。指定しない場合は標準出力                                                              |
| --image <image>           | PostgreSQLのイメージ。16以降が必要。デフォルトはpostgres:18-alpine                                        |
| --set <name=value>        | 実行計画を作るときのPostgreSQLの設定。複数指定できる。例: --set random_page_cost=1.1                      |
| --migration-format <fmt>  | マイグレーションの形式。auto（デフォルト）、goose、sql-migrate、dbmate、golang-migrate、plain             |
| --sqlc <path>             | sqlcの実行ファイル                                                                                        |

解析できないクエリがあった場合は、レポートを出力したうえで終了コード1を返します。seq_scanが見つかっただけなら0です。

**Status**

| Status          | Meaning                                                                                                    |
| --------------- | ---------------------------------------------------------------------------------------------------------- |
| seq_scan        | 使えるインデックスがなく、テーブル全体を読む                                                               |
| full_index_scan | インデックスは使うが、先頭の列で絞り込めていない。ORDER BY id LIMIT 10なら問題ないが、それ以外は要確認     |
| index_scan      | インデックスで絞り込んでいる                                                                               |
| no_scan         | テーブルを読まない。単純なINSERTなど                                                                       |
| error           | PostgreSQLが実行計画を作れなかった                                                                         |

複数のテーブルを読むクエリは、一番悪いものがステータスになります。

**How it works**

1. sqlcにクエリを解析させる。元の設定ファイルや生成コードには触らない
2. コンテナのPostgreSQLにスキーマを適用する
3. `enable_seqscan=off`にして`EXPLAIN (GENERIC_PLAN)`を実行する。クエリ自体は実行しないので、UPDATEやDELETEも解析できる

テーブルは空のままです。空や小さいテーブルでは、インデックスがあってもシーケンシャルスキャンが選ばれるため、
`enable_seqscan=off`でも残るシーケンシャルスキャンを「使えるインデックスがない」と判定します。
本番のデータ量で実際にどの実行計画が選ばれるかまでは分かりません。

## Roadmap

- [x] PostgreSQL
- [ ] MySQL
- [ ] SQLite
- [ ] ダミーデータの投入と、ユーザーが用意したseed用SQLの実行
- [ ] CI向けの終了コードと除外設定

## Development

```
go test ./...                              # Dockerとsqlcが必要
go test ./internal/endtoend -run TestReport -update  # 期待するレポートを更新する
```
