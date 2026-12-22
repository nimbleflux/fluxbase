// Compiled against the generated database.types.ts by
// TestRenderSupabaseDatabase_CompilesWithSupabaseJs in schema_export_supabase_test.go.
//
// A file that merely parses is not enough: when a schema or table in it lacks a
// member supabase-js requires, createClient<Database>() still compiles, but the
// client degrades to untyped and `from('nope').select('nope')` is accepted.
import type { Database } from './database.types.js'
import type {
  GenericRelationship,
  GenericSchema,
  GenericTable,
  GenericView,
} from './generic_types.js'

type Assignable<Source, Target> = Source extends Target ? true : false
// Same type, in the sense that matters here: each is assignable to the other.
type Same<Left, Right> = [Left] extends [Right] ? ([Right] extends [Left] ? true : false) : false
type Expect<Condition extends true> = Condition

// ── The shape supabase-js requires ──────────────────────────────────────────

// Every schema (Functions included) ...
type _Public = Expect<Assignable<Database['public'], GenericSchema>>
type _Analytics = Expect<Assignable<Database['analytics'], GenericSchema>>

// ... every table and view (Relationships included) ...
type _PublicTables = Expect<
  Assignable<Database['public']['Tables'][keyof Database['public']['Tables']], GenericTable>
>
type _PublicViews = Expect<
  Assignable<Database['public']['Views'][keyof Database['public']['Views']], GenericView>
>

// ... and every relationship entry must be one supabase-js can read.
type PostsRelationship = Database['public']['Tables']['posts']['Relationships'][number]
type _Relationship = Expect<Assignable<PostsRelationship, GenericRelationship>>

// ── Column types ────────────────────────────────────────────────────────────

type Posts = Database['public']['Tables']['posts']
type _id = Expect<Same<Posts['Row']['id'], string>>
type _authorId = Expect<Same<Posts['Row']['author_id'], string | null>>
type _status = Expect<Same<Posts['Row']['status'], 'draft' | 'published'>>
type _views = Expect<Same<Posts['Row']['views'], number>>
type _bigint = Expect<Same<Posts['Row']['score'], string | null>>
type _array = Expect<Same<Posts['Row']['tags'], string[] | null>>
type _timestamp = Expect<Same<Posts['Row']['created_at'], string>>

// A column in another schema whose type is a public enum still resolves.
type _crossSchemaEnum = Expect<
  Same<Database['analytics']['Tables']['events']['Row']['mood'], 'sad' | 'ok' | 'happy'>
>

// ── What an insert may omit ─────────────────────────────────────────────────

// NOT NULL without a default is required ...
type _statusRequired = Expect<Same<Pick<Posts['Insert'], 'status'>, { status: 'draft' | 'published' }>>
// @ts-expect-error status cannot be omitted
const missingStatus: Posts['Insert'] = { views: 1 }

// ... nullable or defaulted columns are optional ...
const minimalPost: Posts['Insert'] = { status: 'draft' }
type _authorIdOptional = Expect<Same<Pick<Posts['Insert'], 'author_id'>, { author_id?: string | null }>>
type _viewsOptional = Expect<Same<Pick<Posts['Insert'], 'views'>, { views?: number }>>

// ... so is a primary key that has a default or is an identity ...
type _idOptional = Expect<Same<Pick<Posts['Insert'], 'id'>, { id?: string }>>
type _Identity = Expect<
  Same<Database['public']['Tables']['customers']['Insert'], { id?: number; email: string }>
>

// ... but a primary key WITHOUT a default is an ordinary required column.
type Profiles = Database['public']['Tables']['profiles']
type _profileIdRequired = Expect<Same<Pick<Profiles['Insert'], 'id'>, { id: string }>>
// @ts-expect-error profiles.id has no default
const profileWithoutId: Profiles['Insert'] = {}

// A GENERATED ALWAYS AS ... STORED column is computed, never supplied.
type _generated = Expect<
  Same<Pick<Database['public']['Tables']['orders']['Insert'], 'total'>, { total?: string }>
>

// ── Relationships ───────────────────────────────────────────────────────────

type _foreignKeyName = Expect<Same<PostsRelationship['foreignKeyName'], 'posts_author_id_fkey'>>
// A unique index on posts.author_id makes the relationship one-to-one.
type _oneToOne = Expect<Same<PostsRelationship['isOneToOne'], true>>
type _referenced = Expect<Same<PostsRelationship['referencedRelation'], 'profiles'>>
// A table without foreign keys has an empty (not missing) Relationships list.
const noRelationships: Profiles['Relationships'] = []
