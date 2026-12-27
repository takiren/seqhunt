# seqhunt report

- Image: `postgres:18-alpine`
- Setting: `enable_seqscan=off`

## Summary

| Status | Queries |
| --- | ---: |
| seq_scan | 2 |
| full_index_scan | 0 |
| index_scan | 2 |
| no_scan | 1 |
| error | 0 |
| **total** | 5 |

## Queries

| Query | File | Status |
| --- | --- | --- |
| CreateUser | query.sql | no_scan |
| RenameUser | query.sql | index_scan |
| RenameUsersByName | query.sql | seq_scan |
| DeleteUser | query.sql | index_scan |
| DeleteUsersByName | query.sql | seq_scan |

### CreateUser

```sql
INSERT INTO users (name) VALUES ($1) RETURNING id, name
```

### RenameUser

```sql
UPDATE users SET name = $2 WHERE id = $1
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | index_scan | users_pkey | `(id = $1)` |  |

### RenameUsersByName

```sql
UPDATE users SET name = $1 WHERE name = $2
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | seq_scan |  |  | `(name = $2)` |

### DeleteUser

```sql
DELETE FROM users WHERE id = $1
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | index_scan | users_pkey | `(id = $1)` |  |

### DeleteUsersByName

```sql
DELETE FROM users WHERE name = $1
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | seq_scan |  |  | `(name = $1)` |
