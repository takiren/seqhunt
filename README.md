# seqhunt: It is not guessing, but measuring.

seqhunt finds sqlc queries that cannot use an index, by asking a real PostgreSQL, MySQL or SQLite.

seqhuntはsqlc用に書かれたクエリの実行計画を調べ、インデックスが使われるか使われないかを判定するツールです。
PostgreSQLとMySQLはtestcontainersのコンテナで、SQLiteはseqhuntのプロセス内で動かすので、本番環境や試験環境を汚さずにテストできます。

## Requirements

- macOSまたはLinux
- Docker（SQLiteだけなら不要）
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

| Option | Usage |
| --- | --- |
| -i, --input <file> | sqlcの設定ファイル。指定しなければカレントディレクトリのsqlc.yaml、sqlc.yml、sqlc.jsonを探す |
| -f, --format <fmt> | 出力形式。markdown（デフォルト）、json、yaml |
| -o, --output <file> | 出力先のファイル名。指定しない場合は標準出力 |
| --engine <engine> | 指定したエンジンだけを解析する。postgresql、mysql、sqlite |
| --image <image> | データベースのイメージ。SQLiteでは使えない |
| --set <name=value> | 実行計画を作るときのデータベースの設定。複数指定できる。例: --set random_page_cost=1.1 |
| --seed-rows <n> | 全テーブルにn行のダミーデータを入れて、その行数で選ばれる実行計画を調べる。PostgreSQLのみ対応 |
| --seed-table <name=n> | 特定のテーブルだけ行数を変える。複数指定できる。`--seed-rows`と一緒に使う |
| --migration-format <fmt> | マイグレーションの形式。auto（デフォルト）、goose、sql-migrate、dbmate、golang-migrate、plain |
| --sqlc <path> | sqlcの実行ファイル |

`--image`と`--set`は1つのエンジンにだけ効きます。設定ファイルに複数のエンジンがある場合は、`--engine`と一緒に指定してください。

**Engines**

| Engine | Default image | Version | --set |
| --- | --- | --- | --- |
| postgresql | postgres:18-alpine | 16以降 | PostgreSQLの設定 |
| mysql | mysql:9.7 | 8.0.23以降。MariaDBは未対応 | セッション変数 |
| sqlite | なし | seqhuntに組み込み | automatic_index、case_sensitive_like、foreign_keys（onまたはoff） |

解析できないクエリがあった場合は、レポートを出力したうえで終了コード1を返します。seq_scanが見つかっただけなら0です。

**Status**

| Status          | Meaning                                                                                                    |
| --------------- | ---------------------------------------------------------------------------------------------------------- |
| seq_scan        | 使えるインデックスがなく、テーブル全体を読む                                                               |
| full_index_scan | インデックスは使うが、先頭の列で絞り込めていない。ORDER BY id LIMIT 10なら問題ないが、それ以外は要確認     |
| index_scan      | インデックスで絞り込んでいる                                                                               |
| no_scan         | テーブルを読まない。単純なINSERTなど                                                                       |
| error           | データベースが実行計画を作れなかった、またはseqhuntが実行計画を読めなかった                                                                         |

複数のテーブルを読むクエリは、一番悪いものがステータスになります。

**How it works**

1. sqlcにクエリを解析させる。元の設定ファイルや生成コードには触らない
2. 使い捨てのデータベースにスキーマを適用する
3. `EXPLAIN`で実行計画を調べる。クエリ自体は実行しないので、UPDATEやDELETEも解析できる

テーブルは空のままです。空や小さいテーブルでは、インデックスがあってもテーブル全体を読む実行計画が選ばれやすいため、
エンジンごとに次の方法で、使えるインデックスが選ばれるようにしています。

- PostgreSQL: `enable_seqscan=off`にして`EXPLAIN (GENERIC_PLAN)`を実行する
- MySQL: 統計情報を書き換えて、各テーブルに100万行あるように見せる。
  空のテーブルでも実行計画が作られるように、主キーとユニークキーの末尾に見えない列`seqhunt_padding`を足し、外部キー制約を外す
- SQLite: `ANALYZE`の統計情報を消す。統計情報がなければ、SQLiteは大きなテーブルを想定する

本番のデータ量で実際にどの実行計画が選ばれるかまでは分かりません。行数を決めて調べたいときは、次のダミーデータを使います。

**Seed**

```
seqhunt execute --seed-rows 10000 --seed-table orders=1000000 --seed-table settings=5
```

`--seed-rows`を付けると、テーブルにダミーデータを入れてから実行計画を調べます（PostgreSQLのみ）。
判定の意味が「使えるインデックスがあるか」から「この行数ならどの実行計画が選ばれるか」に変わり、`enable_seqscan=off`も使いません。
小さいテーブルや、多くの行に当てはまる条件では、インデックスがあってもseq_scanになるのが正常です。

- 外部キーは実在する親の行を指し、主キーとユニークキーは重複しない。キーの組み合わせが足りないテーブルは、行数を減らして警告する。
  親が空の場合や、外部キーが複雑に絡み合っている場合など、親の行が見つからないときも警告する
- 部分ユニークインデックスは、データを入れたあとで重複した行を消す。消した行数は警告する
- マイグレーションがデータを入れたテーブルは、そのまま使う。`--seed-table`で指定した場合は入れ替える。
  スキーマを付けずに指定すると、すべてのスキーマの同じ名前のテーブルが対象になる
- トリガーは動かさない
- CHECK制約は外してからデータを入れ、あとで付け直す。`IN (...)`や数値の範囲は値を作るときに使う。
  満たせなかった制約は警告するので、その列で絞り込むクエリの結果は信用しない
- 一意でない列は、1つの値がおよそ10行に現れる（値の種類は最低100、型やCHECKで決まる種類が上限）。NULLにできる列は約10%がNULLになる。
  ただし、外部キーに参照される列と、キーの重複を避けるために使う列はNULLにならない。
  本番の値の偏りとは違うので、結果は目安として使う
- 日時は直近1年、日付は直近10年に散らばる。数値は、CHECKで上限と下限が決まっていなければ小さい値に集まるので、`amount > 1000`のような条件には当てはまりにくい

**Limitations**

- ダミーデータ
  - パーティションテーブルは、値がどのパーティションにも入らないと空のままになり、警告が出る
  - 幾何型や複合型など、値を作れない型の列はNULLかデフォルト値になり、警告が出る
  - 部分ユニークインデックスの重複で消した行を、ほかのテーブルの外部キーが指していることがある
- MySQL
  - 空間インデックスは、使える場合でもseq_scanになる
  - `LIKE ?`は、先頭がワイルドカードでない値が渡されるものとして判定する
  - `COALESCE((SELECT ...), 0)`のように関数の中にサブクエリがあると、実際より良い判定になることがある
  - `WHERE 1 = 0`のように必ず偽になる条件や`LIMIT 0`はerrorになる
  - レポートの条件には、`?`の代わりにseqhuntが入れた仮の値が表示される
- SQLite
  - `ORDER BY id`のように主キーの順で読むだけのクエリは、LIMITがなければseq_scanになる
  - `LIKE ?`は、インデックスを使えるパターンでもスキャンになる
  - 仮想テーブルはfts5とrtreeだけに対応している
  - マイグレーションの`ATTACH`と`VACUUM INTO`は、手元のファイルを守るために拒否する

## Roadmap

- [x] PostgreSQL
- [x] MySQL
- [x] SQLite
- [x] ダミーデータの投入（PostgreSQL）
- [ ] ダミーデータの投入（MySQL、SQLite）
- [ ] ユーザーが用意したseed用SQLの実行
- [ ] CI向けの終了コードと除外設定

## Development

```
go test ./...                              # Dockerとsqlcが必要
go test ./internal/endtoend -run Report -update  # 期待するレポートを更新する
```
