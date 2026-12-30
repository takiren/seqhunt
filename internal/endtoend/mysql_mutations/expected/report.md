# seqhunt report

- Engine: mysql
  - Image: `mysql:9.7`

## Summary

| Status | Queries |
| --- | ---: |
| seq_scan | 7 |
| full_index_scan | 1 |
| index_scan | 5 |
| no_scan | 3 |
| error | 0 |
| **total** | 16 |

## Queries

| Query | Engine | File | Status |
| --- | --- | --- | --- |
| CreateUser | mysql | query.sql | no_scan |
| UpsertUser | mysql | query.sql | no_scan |
| ReplaceUser | mysql | query.sql | no_scan |
| CopyOrders | mysql | query.sql | seq_scan |
| CopyOrder | mysql | query.sql | index_scan |
| RenameUser | mysql | query.sql | index_scan |
| RenameUsersByName | mysql | query.sql | seq_scan |
| RenameFirstUsers | mysql | query.sql | full_index_scan |
| RenameUserOfNote | mysql | query.sql | seq_scan |
| NameUsersByNote | mysql | query.sql | index_scan |
| DeleteUser | mysql | query.sql | index_scan |
| DeleteUsersByName | mysql | query.sql | seq_scan |
| DeleteAllUsers | mysql | query.sql | seq_scan |
| DeleteUsersWithNote | mysql | query.sql | seq_scan |
| DeleteUsersOfOrders | mysql | query.sql | seq_scan |
| DeleteUserOfOrder | mysql | query.sql | index_scan |

### CreateUser

```sql
INSERT INTO users (email, name) VALUES (?, ?)
```

### UpsertUser

```sql
INSERT INTO users (email, name) VALUES (?, ?) ON DUPLICATE KEY UPDATE name = ?
```

### ReplaceUser

```sql
REPLACE INTO users (id, email, name) VALUES (?, ?, ?)
```

### CopyOrders

```sql
INSERT INTO orders (user_id, note) SELECT o.user_id, o.note FROM orders o WHERE o.note = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| orders | seq_scan |  |  | `(o.note = '1')` |

### CopyOrder

```sql
INSERT INTO orders (user_id, note) SELECT o.user_id, o.note FROM orders o WHERE o.id = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| orders | index_scan | PRIMARY | `id = const` |  |

### RenameUser

```sql
UPDATE users SET name = ? WHERE id = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | index_scan | PRIMARY |  | `(users.id = 1)` |

### RenameUsersByName

```sql
UPDATE users SET name = ? WHERE name = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | seq_scan |  |  | `(users.name = '1')` |

### RenameFirstUsers

```sql
UPDATE users SET name = ? ORDER BY id LIMIT ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | full_index_scan | PRIMARY |  |  |

### RenameUserOfNote

```sql
UPDATE users SET name = ? WHERE id = (SELECT o.user_id FROM orders o WHERE o.note = ? LIMIT 1)
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | index_scan | PRIMARY |  | `(users.id = 1)` |
| orders | seq_scan |  |  | `(o.note = '1')` |

### NameUsersByNote

```sql
UPDATE users u JOIN orders o ON o.user_id = u.id SET u.name = o.note WHERE o.id = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| orders | index_scan | PRIMARY | `id = const` |  |
| users | index_scan | PRIMARY | `id = o.user_id` |  |

### DeleteUser

```sql
DELETE FROM users WHERE id = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | index_scan | PRIMARY |  | `(users.id = 1)` |

### DeleteUsersByName

```sql
DELETE FROM users WHERE name = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | seq_scan |  |  | `(users.name = '1')` |

### DeleteAllUsers

```sql
DELETE FROM users
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| users | seq_scan |  |  |  |
| users | seq_scan |  |  |  |

### DeleteUsersWithNote

```sql
DELETE u FROM users u JOIN orders o ON o.user_id = u.id WHERE o.note = ?
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| orders | seq_scan |  |  | `(o.note = '1')` |
| users | index_scan | PRIMARY | `id = o.user_id` |  |

### DeleteUsersOfOrders

```sql
DELETE FROM users WHERE id IN (SELECT o.user_id FROM orders o WHERE o.note = ?)
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| orders | seq_scan |  |  | `(o.note = '1')` |
| users | index_scan | PRIMARY | `id = <subquery2>.user_id` |  |

### DeleteUserOfOrder

```sql
DELETE FROM users WHERE id IN (SELECT o.user_id FROM orders o WHERE o.id = ?)
```

| Table | Scan | Index | Condition | Filter |
| --- | --- | --- | --- | --- |
| orders | index_scan | PRIMARY | `id = const` |  |
| users | index_scan | PRIMARY | `id = o.user_id` |  |
