---
editUrl: false
next: false
prev: false
title: "UpsertOptions"
---

Options for upsert operations (Supabase-compatible)

## Properties

| Property | Type | Description |
| ------ | ------ | ------ |
| <a id="defaulttonull"></a> `defaultToNull?` | `boolean` | Supabase parity for upsert conflict handling. When true (the default), columns the payload omits are set to NULL on conflict. When false, those columns keep their existing values (PostgREST `missing=default`). **Default** `true` |
| <a id="ignoreduplicates"></a> `ignoreDuplicates?` | `boolean` | If true, duplicate rows are ignored (not upserted) **Default** `false` |
| <a id="onconflict"></a> `onConflict?` | `string` | Comma-separated columns to use for conflict resolution **Examples** `'email'` `'user_id,tenant_id'` |
