# seqhunt report

- Engine: sqlite
  - Setting: `automatic_index=off`
  - Setting: `foreign_keys=off`

## Summary

| Status | Queries |
| --- | ---: |
| seq_scan | 3 |
| full_index_scan | 0 |
| index_scan | 3 |
| no_scan | 2 |
| error | 0 |
| **total** | 8 |

## Queries

| Query | Engine | File | Status |
| --- | --- | --- | --- |
| CreateUser | sqlite | query.sql | no_scan |
| CountName | sqlite | query.sql | no_scan |
| CopyNames | sqlite | query.sql | index_scan |
| RenameUser | sqlite | query.sql | index_scan |
| RenameUsersByName | sqlite | query.sql | seq_scan |
| DeleteUser | sqlite | query.sql | index_scan |
| DeleteUsersByName | sqlite | query.sql | seq_scan |
| DeleteUsers | sqlite | query.sql | seq_scan |

### CreateUser

```sql
INSERT INTO users (name) VALUES (?) RETURNING id, name
```

### CountName

```sql
INSERT INTO names (name) VALUES (?)
ON CONFLICT (name) DO UPDATE SET uses = uses + 1
```

### CopyNames

```sql
INSERT INTO names (name) SELECT name FROM users WHERE id > ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | index_scan | INTEGER PRIMARY KEY | `(rowid>?)` |  |

### RenameUser

```sql
UPDATE users SET name = ? WHERE id = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | index_scan | INTEGER PRIMARY KEY | `(rowid=?)` |  |

### RenameUsersByName

```sql
UPDATE users SET name = ?1 WHERE name = ?2
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | seq_scan |  |  |  |

### DeleteUser

```sql
DELETE FROM users WHERE id = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | index_scan | INTEGER PRIMARY KEY | `(rowid=?)` |  |

### DeleteUsersByName

```sql
DELETE FROM users WHERE name = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | seq_scan |  |  |  |

### DeleteUsers

```sql
DELETE FROM users
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | seq_scan |  |  |  |
