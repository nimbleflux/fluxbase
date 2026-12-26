/**
 * Core types for the Fluxbase SDK
 */

/**
 * Storage adapter for persisting auth state.
 *
 * Implements the same subset of the Web `Storage` interface used by the SDK
 * (`getItem`, `setItem`, `removeItem`). This lets callers swap the default
 * `localStorage`/in-memory storage for a custom store — most commonly a
 * cookie-backed adapter for SSR frameworks (Next.js, SvelteKit, Nuxt) where
 * the session must be read from an httpOnly cookie on the server.
 *
 * @example
 * ```typescript
 * import type { StorageAdapter } from '@nimbleflux/fluxbase-sdk'
 *
 * const memoryAdapter: StorageAdapter = {
 *   getItem: (k) => myMap.get(k) ?? null,
 *   setItem: (k, v) => myMap.set(k, v),
 *   removeItem: (k) => myMap.delete(k),
 * }
 * ```
 */
export interface StorageAdapter {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

/**
 * Client configuration options (Supabase-compatible)
 * These options are passed as the third parameter to createClient()
 */
export interface FluxbaseClientOptions {
  /**
   * Authentication options
   */
  auth?: {
    /**
     * Access token for authentication
     */
    token?: string;

    /**
     * Auto-refresh token when it expires
     * @default true
     */
    autoRefresh?: boolean;

    /**
     * Persist auth state in localStorage
     * @default true
     */
    persist?: boolean;

    /**
     * Custom storage adapter for persisting the auth session.
     *
     * When provided, this adapter is always used (over the default
     * localStorage/in-memory choice) — useful for SSR frameworks that need
     * to back the session with an httpOnly cookie. When omitted, the SDK
     * falls back to its default behavior (localStorage in browsers, in-memory
     * in Node/SSR).
     */
    storage?: StorageAdapter;
  };

  /**
   * Whether this is a service role client
   * When true, enables service_role features like onBehalfOf for job submission
   * @internal
   */
  serviceRole?: boolean;

  /**
   * Global headers to include in all requests
   */
  headers?: Record<string, string>;

  /**
   * Request timeout in milliseconds
   * @default 30000
   */
  timeout?: number;

  /**
   * Enable debug logging
   * @default false
   */
  debug?: boolean;
}

export interface AuthSession {
  user: User;
  access_token: string;
  refresh_token: string;
  expires_in: number;
  expires_at?: number;
  /** True for sessions created by signInAnonymously */
  is_anonymous?: boolean;
}

export interface User {
  id: string;
  email: string;
  email_verified: boolean;
  /** @deprecated Server wire field is optional (omitempty) and admin-managed */
  role?: string;
  /** @deprecated Server sends `user_metadata` / `app_metadata`; kept for backwards compatibility */
  metadata?: Record<string, unknown> | null;
  /** User-editable metadata (auth.users.user_metadata) */
  user_metadata?: Record<string, unknown> | null;
  /** Application/admin-only metadata (auth.users.app_metadata) */
  app_metadata?: Record<string, unknown> | null;
  created_at: string;
  updated_at: string;
}

export interface SignInCredentials {
  email: string;
  password: string;
  /** CAPTCHA token for bot protection (optional, required if CAPTCHA is enabled) */
  captchaToken?: string;
  /** Challenge ID from pre-flight CAPTCHA check (for adaptive trust) */
  challengeId?: string;
  /** Device fingerprint for trust tracking (optional) */
  deviceFingerprint?: string;
}

export interface SignUpCredentials {
  email: string;
  password: string;
  /** CAPTCHA token for bot protection (optional, required if CAPTCHA is enabled) */
  captchaToken?: string;
  /** Challenge ID from pre-flight CAPTCHA check (for adaptive trust) */
  challengeId?: string;
  /** Device fingerprint for trust tracking (optional) */
  deviceFingerprint?: string;
  options?: {
    /** User metadata to store in raw_user_meta_data (Supabase-compatible) */
    data?: Record<string, unknown>;
  };
}

/**
 * Wire body of POST /api/v1/auth/signin (Go auth.SignInRequest).
 */
export interface SignInBody {
  email: string;
  password: string;
  captcha_token?: string;
  challenge_id?: string;
  device_fingerprint?: string;
}

/**
 * Wire body of POST /api/v1/auth/signup (Go auth.SignUpRequest).
 * app_metadata is intentionally absent — the server strips it on signup.
 */
export interface SignUpBody extends SignInBody {
  user_metadata?: Record<string, unknown>;
}

/**
 * Wire body of POST /api/v1/auth/captcha/check (adaptive trust pre-flight).
 */
export interface CaptchaCheckBody {
  endpoint: string;
  email?: string;
  device_fingerprint?: string;
  trust_token?: string;
}

/**
 * Wire body of PATCH /api/v1/auth/user (self-service profile update).
 */
export interface UpdateUserBody {
  email?: string;
  password?: string;
  user_metadata?: Record<string, unknown>;
  nonce?: string;
}

/**
 * Wire body of POST /api/v1/auth/password/reset.
 */
export interface PasswordResetBody {
  email: string;
  redirect_to?: string;
  captcha_token?: string;
}

/**
 * Wire body of POST /api/v1/auth/magiclink.
 */
export interface MagicLinkBody {
  email: string;
  redirect_to?: string | undefined;
  captcha_token?: string;
}

/**
 * User attributes for updateUser (Supabase-compatible)
 */
export interface UpdateUserAttributes {
  /** New email address */
  email?: string;
  /** New password */
  password?: string;
  /** User metadata (Supabase-compatible) */
  data?: Record<string, unknown>;
  /** Nonce for password update reauthentication */
  nonce?: string;
}

export interface AuthResponse {
  user: User;
  access_token: string;
  refresh_token: string;
  expires_in: number;
  /** Signups requiring email verification return no tokens and this flag */
  requires_email_verification?: boolean;
  /** Issued after CAPTCHA verification for subsequent trust checks */
  trust_token?: string;
  /** Human-readable message (present on requires_email_verification responses) */
  message?: string;
}

/**
 * Request body for account self-service deletion (deleteAccount)
 */
export interface DeleteAccountRequest {
  /**
   * Current password. Required only when the account has a password
   * credential; OAuth-only accounts may omit it.
   */
  password?: string;
}

/**
 * MFA Factor (Supabase-compatible)
 */
export interface Factor {
  id: string;
  type: "totp" | "phone";
  status: "verified" | "unverified";
  created_at: string;
  updated_at: string;
  friendly_name?: string;
}

/**
 * TOTP setup details (Supabase-compatible)
 */
export interface TOTPSetup {
  qr_code: string;
  secret: string;
  uri: string;
}

/**
 * MFA enroll response (Supabase-compatible)
 */
export interface TwoFactorSetupResponse {
  id: string;
  type: "totp";
  totp: TOTPSetup;
}

/**
 * MFA enable response - returned when activating 2FA after setup
 */
export interface TwoFactorEnableResponse {
  success: boolean;
  backup_codes: string[];
  message: string;
}

/**
 * MFA login response - returned when verifying 2FA during login
 */
export interface TwoFactorLoginResponse {
  access_token: string;
  refresh_token: string;
  user: User;
  token_type?: string;
  expires_in?: number;
}

/**
 * MFA status response (Supabase-compatible)
 */
export interface TwoFactorStatusResponse {
  all: Factor[];
  totp: Factor[];
}

/**
 * MFA unenroll response (Supabase-compatible)
 */
export interface TwoFactorDisableResponse {
  id: string;
}

export interface TwoFactorVerifyRequest {
  /** Short-lived signed token returned by signIn when requires_2fa is true */
  mfa_token: string;
  /** User ID (optional; must match the token's user when provided) */
  user_id?: string;
  code: string;
}

export interface SignInWith2FAResponse {
  requires_2fa: boolean;
  user_id: string;
  /** Short-lived signed token required by verify2FA */
  mfa_token: string;
  message: string;
}

export interface FluxbaseError extends Error {
  status?: number;
  code?: string;
  details?: unknown;
}

export type HttpMethod = "GET" | "POST" | "PUT" | "PATCH" | "DELETE" | "HEAD";

export interface RequestOptions {
  method: HttpMethod;
  headers?: Record<string, string>;
  body?: unknown;
  timeout?: number;
}

export interface PostgrestError {
  message: string;
  details?: string;
  hint?: string;
  code?: string;
}

export interface PostgrestResponse<T> {
  data: T | null;
  error: PostgrestError | null;
  count: number | null;
  status: number;
  statusText: string;
}

/**
 * Count type for select queries (Supabase-compatible)
 * - 'exact': Returns the exact count of rows (SELECT COUNT(*))
 * - 'planned': Uses PostgreSQL's query planner estimate (faster, less accurate)
 * - 'estimated': Uses statistics-based estimate (fastest, least accurate)
 */
export type CountType = "exact" | "planned" | "estimated";

/**
 * Options for select queries (Supabase-compatible)
 */
export interface SelectOptions {
  /**
   * Count type to use for the query
   * When specified, the count will be returned in the response
   */
  count?: CountType;
  /**
   * If true, only returns count without fetching data (HEAD request)
   * Useful for getting total count without transferring row data
   */
  head?: boolean;
}

export type FilterOperator =
  | "eq" // equals
  | "neq" // not equals
  | "gt" // greater than
  | "gte" // greater than or equal
  | "lt" // less than
  | "lte" // less than or equal
  | "like" // LIKE operator (case-sensitive)
  | "ilike" // ILIKE operator (case-insensitive)
  | "is" // IS operator (for null checks)
  | "in" // IN operator
  | "cs" // contains (array/JSONB)
  | "cd" // contained by (array/JSONB)
  | "ov" // overlaps (array)
  | "sl" // strictly left of (range)
  | "sr" // strictly right of (range)
  | "nxr" // does not extend to right (range)
  | "nxl" // does not extend to left (range)
  | "adj" // adjacent to (range)
  | "not" // negates another operator
  | "fts" // full text search
  | "plfts" // phrase full text search
  | "wfts" // web full text search
  // PostGIS spatial operators
  | "st_intersects" // geometries intersect
  | "st_contains" // geometry A contains B
  | "st_within" // geometry A is within B
  | "st_dwithin" // geometries within distance
  | "st_distance" // distance between geometries
  | "st_touches" // geometries touch
  | "st_crosses" // geometries cross
  | "st_overlaps" // geometries overlap
  | "between" // inclusive range filter (value >= min AND value <= max)
  | "not.between" // exclusive range filter (value < min OR value > max)
  // pgvector similarity operators
  | "vec_l2" // L2/Euclidean distance <-> (lower = more similar)
  | "vec_cos" // Cosine distance <=> (lower = more similar)
  | "vec_ip"; // Negative inner product <#> (lower = more similar)

export interface QueryFilter {
  column: string;
  operator: FilterOperator;
  value: unknown;
}

export type OrderDirection = "asc" | "desc";

export interface OrderBy {
  column: string;
  direction: OrderDirection;
  nulls?: "first" | "last";
  /** Vector operator for similarity ordering (vec_l2, vec_cos, vec_ip) */
  vectorOp?: "vec_l2" | "vec_cos" | "vec_ip";
  /** Vector value for similarity ordering */
  vectorValue?: number[];
}

/**
 * Options for upsert operations (Supabase-compatible)
 */
export interface UpsertOptions {
  /**
   * Comma-separated columns to use for conflict resolution
   * @example 'email'
   * @example 'user_id,tenant_id'
   */
  onConflict?: string;

  /**
   * If true, duplicate rows are ignored (not upserted)
   * @default false
   */
  ignoreDuplicates?: boolean;

  /**
   * Supabase parity for upsert conflict handling. When true (the default),
   * columns the payload omits are set to NULL on conflict. When false, those
   * columns keep their existing values (PostgREST `missing=default`).
   * @default true
   */
  defaultToNull?: boolean;
}

export interface RealtimeMessage {
  type:
    | "subscribe"
    | "unsubscribe"
    | "heartbeat"
    | "broadcast"
    | "presence"
    | "ack"
    | "error"
    | "postgres_changes"
    | "access_token";
  channel?: string;
  event?: string; // INSERT, UPDATE, DELETE, or *
  schema?: string;
  table?: string;
  filter?: string; // Supabase-compatible filter: column=operator.value
  payload?: unknown;
  error?: string;
  config?: PostgresChangesConfig; // Alternative format for postgres_changes
  presence?: unknown; // Presence state data
  broadcast?: unknown; // Broadcast message data
  messageId?: string; // Message ID for acknowledgments
  status?: string; // Status for acknowledgment messages
  subscription_id?: string; // Subscription ID for unsubscribe
  token?: string; // JWT token for access_token message type
}

/**
 * Payload of realtime `ack` messages. The Go server nests all ack fields
 * INSIDE `payload` (e.g. `{ type: "ack", payload: { messageId, status } }`
 * for broadcast acks, `{ subscribed, subscription_id, schema, table, event }`
 * for subscribe acks, `{ type: "access_token", updated: true }` for token
 * updates).
 */
export interface RealtimeAckPayload {
  /** Broadcast ack: id of the acknowledged client message */
  messageId?: string;
  /** Broadcast ack: delivery status */
  status?: string;
  subscribed?: boolean;
  unsubscribed?: boolean;
  subscription_id?: string;
  schema?: string;
  table?: string;
  event?: string;
  filter?: string;
  execution_id?: string;
  /** "access_token" for token updates, "all_logs" for subscribe_all_logs acks */
  type?: string;
  updated?: boolean;
  category?: string;
  levels?: string[];
}

/**
 * Broadcast event data carried inside broadcast messages
 * (`{ type: "broadcast", payload: { broadcast: {...} } }`).
 */
export interface RealtimeBroadcastData {
  event: string;
  payload?: unknown;
  /** Present on legacy frames: true when the sender is the current client */
  self?: boolean;
}

/**
 * Wire payload of realtime postgres change events
 * (mirrors the Go `realtime.ChangeEvent` struct, plus legacy field aliases).
 */
export interface RealtimeChangeEvent {
  /** Event type: INSERT, UPDATE, or DELETE */
  type?: string;
  /** @deprecated Legacy alias of `type` */
  eventType?: string;
  schema?: string;
  table?: string;
  /** New record data (Go sends `record`) */
  record?: Record<string, unknown> | null;
  /** @deprecated Legacy alias of `record` */
  new_record?: Record<string, unknown> | null;
  /** Old record data for UPDATE/DELETE (Go sends `old_record`) */
  old_record?: Record<string, unknown> | null;
  /** Legacy aliases */
  timestamp?: string;
  commit_timestamp?: string;
  new?: Record<string, unknown> | null;
  old?: Record<string, unknown> | null;
  errors?: string[] | string | null;
}

/** Envelope of broadcast server-message payloads: `{ broadcast: ... }` */
export interface RealtimeBroadcastEnvelope {
  broadcast: RealtimeBroadcastData;
}

/** Envelope of presence server-message payloads: `{ presence: ... }` */
export interface RealtimePresenceEnvelope {
  presence: RealtimePresencePayload;
}

/**
 * Discriminated union of every message type the realtime server sends to
 * clients (mirrors the Go MessageType constants: subscribe, unsubscribe,
 * heartbeat, broadcast, presence, error, ack, postgres_changes, access_token,
 * subscribe_logs, execution_log, subscribe_all_logs, log_entry).
 */
export type RealtimeServerMessage =
  | { type: "subscribe"; channel?: string; payload?: RealtimeAckPayload }
  | { type: "unsubscribe"; channel?: string; payload?: RealtimeAckPayload }
  | { type: "heartbeat"; channel?: string }
  | {
      type: "broadcast";
      channel?: string;
      payload?: RealtimeBroadcastEnvelope;
    }
  | {
      type: "presence";
      channel?: string;
      payload?: RealtimePresenceEnvelope;
    }
  | { type: "error"; channel?: string; error?: string; payload?: unknown }
  | { type: "ack"; channel?: string; payload?: RealtimeAckPayload }
  | {
      type: "postgres_changes";
      channel?: string;
      payload?: RealtimeChangeEvent;
    }
  | { type: "access_token"; channel?: string; payload?: RealtimeAckPayload }
  | { type: "subscribe_logs"; channel?: string; payload?: RealtimeAckPayload }
  | {
      type: "execution_log";
      channel?: string;
      payload?: ExecutionLogEvent;
    }
  | {
      type: "subscribe_all_logs";
      channel?: string;
      payload?: RealtimeAckPayload;
    }
  | { type: "log_entry"; channel?: string; payload?: ExecutionLogEvent };

export interface PostgresChangesConfig {
  event: "INSERT" | "UPDATE" | "DELETE" | "*";
  schema: string;
  table: string;
  filter?: string; // Optional filter: column=operator.value
}

/**
 * Realtime postgres_changes payload structure
 * Compatible with Supabase realtime payloads
 */
export interface RealtimePostgresChangesPayload<T = unknown> {
  /** Event type (Supabase-compatible field name) */
  eventType: "INSERT" | "UPDATE" | "DELETE" | "*";
  /** Database schema */
  schema: string;
  /** Table name */
  table: string;
  /** Commit timestamp (Supabase-compatible field name) */
  commit_timestamp: string;
  /** New record data (Supabase-compatible field name) */
  new: T;
  /** Old record data (Supabase-compatible field name) */
  old: T;
  /** Error message if any */
  errors: string | null;
}

/**
 * @deprecated Use RealtimePostgresChangesPayload instead
 */
export interface RealtimeChangePayload {
  /** @deprecated Use eventType instead */
  type: "INSERT" | "UPDATE" | "DELETE";
  schema: string;
  table: string;
  /** @deprecated Use 'new' instead */
  new_record?: Record<string, unknown>;
  /** @deprecated Use 'old' instead */
  old_record?: Record<string, unknown>;
  /** @deprecated Use commit_timestamp instead */
  timestamp: string;
}

export type RealtimeCallback = (
  payload: RealtimePostgresChangesPayload,
) => void;

/**
 * Realtime channel configuration options
 */
export interface RealtimeChannelConfig {
  broadcast?: {
    self?: boolean; // Receive own broadcasts (default: false)
    ack?: boolean; // Request acknowledgment (default: false)
    ackTimeout?: number; // Acknowledgment timeout in milliseconds (default: 5000)
  };
  presence?: {
    key?: string; // Custom presence key (default: auto-generated)
  };
}

/**
 * Presence state for a user
 */
export interface PresenceState {
  [key: string]: unknown;
}

/**
 * Realtime presence payload structure
 */
export interface RealtimePresencePayload {
  event: "sync" | "join" | "leave";
  key?: string;
  newPresences?: PresenceState[];
  leftPresences?: PresenceState[];
  currentPresences?: Record<string, PresenceState[]>;
}

/**
 * Presence callback type
 */
export type PresenceCallback = (payload: RealtimePresencePayload) => void;

/**
 * Broadcast message structure
 */
export interface BroadcastMessage {
  type: "broadcast";
  event: string;
  payload: unknown;
}

/**
 * Realtime broadcast payload structure
 */
export interface RealtimeBroadcastPayload {
  event: string;
  payload: unknown;
}

/**
 * Broadcast callback type
 */
export type BroadcastCallback = (payload: RealtimeBroadcastPayload) => void;

/**
 * File object returned by storage operations
 * Compatible with Supabase FileObject structure
 */
export interface FileObject {
  name: string;
  id?: string;
  bucket_id?: string;
  owner?: string;
  created_at?: string;
  updated_at?: string;
  last_accessed_at?: string;
  metadata?: Record<string, unknown>;
}

/**
 * @deprecated Use FileObject instead. This alias is provided for backwards compatibility.
 */
export type StorageObject = FileObject;

/**
 * Upload progress information
 */
export interface UploadProgress {
  /** Number of bytes uploaded so far */
  loaded: number;
  /** Total number of bytes to upload */
  total: number;
  /** Upload percentage (0-100) */
  percentage: number;
}

export interface UploadOptions {
  contentType?: string;
  /**
   * Custom metadata to attach to the file.
   * Sent as `metadata_<key>` form fields (the only form of metadata the
   * server's upload handler reads).
   */
  metadata?: Record<string, string>;
  /**
   * @deprecated Not read by the server's upload handler; accepted for
   * backwards compatibility but not transmitted.
   */
  cacheControl?: string;
  /**
   * @deprecated Not read by the server's upload handler; uploads always
   * upsert (ON CONFLICT (bucket_id, path) DO UPDATE).
   */
  upsert?: boolean;
  /** Optional callback to track upload progress */
  onUploadProgress?: (progress: UploadProgress) => void;
}

/**
 * Wire response of the storage upload endpoint (POST /api/v1/storage/:bucket/:key).
 * The server has no object id — clients derive one from `key`.
 */
export interface FileUploadResponse {
  key: string;
  bucket: string;
  size: number;
  content_type: string;
  last_modified: string;
  owner_id?: string;
}

/**
 * Options for streaming uploads (memory-efficient for large files)
 */
export interface StreamUploadOptions {
  /** MIME type of the file */
  contentType?: string;
  /** Custom metadata to attach to the file */
  metadata?: Record<string, string>;
  /** Cache-Control header value */
  cacheControl?: string;
  /** If true, overwrite existing file at this path */
  upsert?: boolean;
  /** AbortSignal to cancel the upload */
  signal?: AbortSignal;
  /** Optional callback to track upload progress */
  onUploadProgress?: (progress: UploadProgress) => void;
}

export interface ListOptions {
  prefix?: string;
  limit?: number;
  offset?: number;
}

export interface SignedUrlOptions {
  /** Expiration time in seconds (default: 3600 = 1 hour) */
  expiresIn?: number;
  /** Image transformation options (only applies to images) */
  transform?: TransformOptions;
}

export interface DownloadOptions {
  /** If true, returns a ReadableStream instead of Blob */
  stream?: boolean;
  /**
   * Timeout in milliseconds for the download request.
   * For streaming downloads, this applies to the initial response.
   * Set to 0 or undefined for no timeout (recommended for large files).
   * @default undefined (no timeout for streaming, 30000 for non-streaming)
   */
  timeout?: number;
  /** AbortSignal to cancel the download */
  signal?: AbortSignal;
}

/** Response type for stream downloads, includes file size from Content-Length header */
export interface StreamDownloadData {
  /** The readable stream for the file content */
  stream: ReadableStream<Uint8Array>;
  /** File size in bytes from Content-Length header, or null if unknown */
  size: number | null;
}

/** Options for resumable chunked downloads */
export interface ResumableDownloadOptions {
  /**
   * Chunk size in bytes for each download request.
   * @default 5242880 (5MB)
   */
  chunkSize?: number;
  /**
   * Number of retry attempts per chunk on failure.
   * @default 3
   */
  maxRetries?: number;
  /**
   * Base delay in milliseconds for exponential backoff.
   * @default 1000
   */
  retryDelayMs?: number;
  /**
   * Timeout in milliseconds per chunk request.
   * @default 30000
   */
  chunkTimeout?: number;
  /** AbortSignal to cancel the download */
  signal?: AbortSignal;
  /** Callback for download progress */
  onProgress?: (progress: DownloadProgress) => void;
}

/** Download progress information */
export interface DownloadProgress {
  /** Number of bytes downloaded so far */
  loaded: number;
  /** Total file size in bytes, or null if unknown */
  total: number | null;
  /** Download percentage (0-100), or null if total is unknown */
  percentage: number | null;
  /** Current chunk being downloaded (1-indexed) */
  currentChunk: number;
  /** Total number of chunks, or null if total size unknown */
  totalChunks: number | null;
  /** Transfer rate in bytes per second */
  bytesPerSecond: number;
}

/** Response type for resumable downloads - stream abstracts chunking */
export interface ResumableDownloadData {
  /** The readable stream for the file content (abstracts chunking internally) */
  stream: ReadableStream<Uint8Array>;
  /** File size in bytes from HEAD request, or null if unknown */
  size: number | null;
}

/** Options for resumable chunked uploads */
export interface ResumableUploadOptions {
  /**
   * Chunk size in bytes for each upload request.
   * @default 5242880 (5MB)
   */
  chunkSize?: number;
  /**
   * Number of retry attempts per chunk on failure.
   * @default 3
   */
  maxRetries?: number;
  /**
   * Base delay in milliseconds for exponential backoff.
   * @default 1000
   */
  retryDelayMs?: number;
  /**
   * Timeout in milliseconds per chunk request.
   * @default 60000 (1 minute)
   */
  chunkTimeout?: number;
  /** AbortSignal to cancel the upload */
  signal?: AbortSignal;
  /** Callback for upload progress */
  onProgress?: (progress: ResumableUploadProgress) => void;
  /** MIME type of the file */
  contentType?: string;
  /** Custom metadata to attach to the file */
  metadata?: Record<string, string>;
  /** Cache-Control header value */
  cacheControl?: string;
  /** Existing upload session ID to resume (optional) */
  resumeSessionId?: string;
}

/** Upload progress information for resumable uploads */
export interface ResumableUploadProgress {
  /** Number of bytes uploaded so far */
  loaded: number;
  /** Total file size in bytes */
  total: number;
  /** Upload percentage (0-100) */
  percentage: number;
  /** Current chunk being uploaded (1-indexed) */
  currentChunk: number;
  /** Total number of chunks */
  totalChunks: number;
  /** Transfer rate in bytes per second */
  bytesPerSecond: number;
  /** Upload session ID (for resume capability) */
  sessionId: string;
}

/** Chunked upload session information */
export interface ChunkedUploadSession {
  /** Unique session identifier for resume */
  sessionId: string;
  /** Target bucket */
  bucket: string;
  /** Target file path */
  path: string;
  /** Total file size */
  totalSize: number;
  /** Chunk size used */
  chunkSize: number;
  /** Total number of chunks */
  totalChunks: number;
  /** Array of completed chunk indices (0-indexed) */
  completedChunks: number[];
  /** Session status */
  status: "active" | "completing" | "completed" | "aborted" | "expired";
  /** Session expiration time */
  expiresAt: string;
  /** Session creation time */
  createdAt: string;
}

/** Response from initializing a chunked upload */
export interface InitChunkedUploadResponse {
  session: ChunkedUploadSession;
}

/** Response from uploading a chunk */
export interface UploadChunkResponse {
  /** Chunk index that was uploaded */
  chunkIndex: number;
  /** ETag of the uploaded chunk */
  etag?: string;
  /** Size of the uploaded chunk in bytes */
  size: number;
  /** Updated session info */
  session: ChunkedUploadSession;
}

/** Response from completing a chunked upload */
export interface CompleteChunkedUploadResponse {
  /** Unique identifier for the uploaded file */
  id: string;
  /** File path within the bucket */
  path: string;
  /** Full path including bucket name */
  fullPath: string;
  /** Total file size in bytes */
  size: number;
  /** Content type of the file */
  contentType?: string;
}

// File Sharing Types (RLS)
export interface ShareFileOptions {
  userId: string;
  permission: "read" | "write";
}

export interface FileShare {
  user_id: string;
  permission: "read" | "write";
  created_at: string;
}

// Bucket Settings Types (RLS)
export interface BucketSettings {
  public?: boolean;
  allowed_mime_types?: string[];
  max_file_size?: number;
}

export interface Bucket {
  id: string;
  name: string;
  public: boolean;
  allowed_mime_types: string[];
  max_file_size?: number;
  created_at: string;
  updated_at: string;
}

// Password Reset Types
export interface PasswordResetRequest {
  email: string;
  /** CAPTCHA token for bot protection (optional, required if CAPTCHA is enabled) */
  captcha_token?: string;
}

/**
 * Password reset email sent response (Supabase-compatible)
 * Returns OTP-style response similar to Supabase's AuthOtpResponse
 */
export interface PasswordResetResponse {
  user: null;
  session: null;
  messageId?: string;
}

export interface VerifyResetTokenRequest {
  token: string;
}

/**
 * Verify password reset token response (Fluxbase extension)
 */
export interface VerifyResetTokenResponse {
  valid: boolean;
  message: string;
}

export interface ResetPasswordRequest {
  token: string;
  new_password: string;
}

/**
 * Reset password completion response (Supabase-compatible)
 * Returns user and session after successful password reset
 */
export type ResetPasswordResponse = AuthResponseData;

// Magic Link Types
export interface MagicLinkOptions {
  redirect_to?: string;
  /** CAPTCHA token for bot protection (optional, required if CAPTCHA is enabled) */
  captchaToken?: string;
}

export interface MagicLinkRequest {
  email: string;
  redirect_to?: string;
  captcha_token?: string;
}

/**
 * Magic link sent response (Supabase-compatible)
 * Returns OTP-style response similar to Supabase's AuthOtpResponse
 */
export interface MagicLinkResponse {
  user: null;
  session: null;
  messageId?: string;
}

export interface VerifyMagicLinkRequest {
  token: string;
}

// Anonymous Auth Types
export interface AnonymousSignInResponse extends AuthResponse {
  is_anonymous: boolean;
}

/**
 * Options for signInAnonymously (Supabase parity)
 */
export interface SignInAnonymouslyOptions {
  /**
   * User metadata to attach to the anonymous identity
   */
  data?: Record<string, unknown>;
}

// OAuth Types
export interface OAuthProviderInfo {
  id: string;
  name: string;
  enabled: boolean;
  authorize_url?: string;
}

export interface OAuthProvidersResponse {
  providers: OAuthProviderInfo[];
}

export interface OAuthOptions {
  redirect_to?: string; // Post-login redirect URL (where to go after successful login)
  redirect_uri?: string; // OAuth callback URL (where OAuth provider redirects with code)
  scopes?: string[];
}

export interface OAuthUrlResponse {
  url: string;
  provider: string;
}

// OAuth Logout Types
/**
 * Options for OAuth logout
 */
export interface OAuthLogoutOptions {
  /** URL to redirect to after logout completes */
  redirect_url?: string;
}

/**
 * Response from OAuth logout endpoint
 */
export interface OAuthLogoutResponse {
  /** OAuth provider name */
  provider: string;
  /** Whether local JWT tokens were revoked */
  local_tokens_revoked: boolean;
  /** Whether the token was revoked at the OAuth provider */
  provider_token_revoked: boolean;
  /** Whether the user should be redirected to the provider's logout page */
  requires_redirect?: boolean;
  /** URL to redirect to for OIDC logout (if requires_redirect is true) */
  redirect_url?: string;
  /** Warning message if something failed but logout still proceeded */
  warning?: string;
}

// Provider Token Types
/**
 * Response from the provider token endpoint
 * Contains OAuth tokens that can be used to call provider APIs (e.g., Google Drive)
 */
export interface ProviderTokenResponse {
  /** OAuth provider name (e.g., 'google', 'github') */
  provider: string;
  /** Provider access token - use this to call provider APIs */
  access_token: string;
  /** Provider refresh token (may be empty for some providers) */
  refresh_token?: string;
  /** Token expiry timestamp in RFC3339 format */
  token_expiry: string;
  /** Seconds until token expires (0 if already expired) */
  expires_in: number;
  /** OpenID Connect ID token (if available) */
  id_token?: string;
  /** OAuth scopes granted for this token */
  scopes?: string[];
  /** Token type (always 'Bearer') */
  token_type: string;
}

/**
 * Error response when provider token is not found
 */
export interface ProviderTokenNotFoundError {
  /** Error message */
  error: string;
  /** Error code for programmatic handling */
  error_code: "oauth_token_not_found";
  /** Hint for resolving the error */
  error_hint: string;
  /** Provider name */
  provider: string;
  /** URL to initiate OAuth flow for this provider */
  authorize_url: string;
}

// SAML SSO Types
/**
 * SAML Identity Provider configuration
 */
export interface SAMLProvider {
  /** Unique provider identifier (slug name) */
  id: string;
  /** Display name of the provider */
  name: string;
  /** Whether the provider is enabled */
  enabled: boolean;
  /** Provider's entity ID (used for SP metadata) */
  entity_id: string;
  /** SSO endpoint URL */
  sso_url: string;
  /** Single Logout endpoint URL (optional) */
  slo_url?: string;
}

/**
 * Response containing list of SAML providers
 */
export interface SAMLProvidersResponse {
  providers: SAMLProvider[];
}

/**
 * Options for initiating SAML login
 */
export interface SAMLLoginOptions {
  /** URL to redirect after successful authentication */
  redirectUrl?: string;
}

/**
 * Response containing SAML login URL
 */
export interface SAMLLoginResponse {
  /** URL to redirect user to for SAML authentication */
  url: string;
  /** Provider name */
  provider: string;
}

/**
 * SAML session information
 */
export interface SAMLSession {
  /** Session ID */
  id: string;
  /** User ID */
  user_id: string;
  /** Provider name */
  provider_name: string;
  /** SAML NameID */
  name_id: string;
  /** Session index from IdP */
  session_index?: string;
  /** SAML attributes */
  attributes?: Record<string, string[]>;
  /** Session expiration time */
  expires_at?: string;
  /** Session creation time */
  created_at: string;
}

// OTP (One-Time Password) Types
export type OTPType =
  | "signup"
  | "invite"
  | "magiclink"
  | "recovery"
  | "email_change"
  | "sms"
  | "phone_change"
  | "email";

export interface SignInWithOtpCredentials {
  email?: string;
  phone?: string;
  options?: {
    emailRedirectTo?: string;
    shouldCreateUser?: boolean;
    data?: Record<string, unknown>;
    captchaToken?: string;
  };
}

export interface VerifyOtpParams {
  email?: string;
  phone?: string;
  token: string;
  type: OTPType;
  options?: {
    redirectTo?: string;
    captchaToken?: string;
  };
}

export interface ResendOtpParams {
  type: "signup" | "sms" | "email";
  email?: string;
  phone?: string;
  options?: {
    emailRedirectTo?: string;
    captchaToken?: string;
  };
}

export interface OTPResponse {
  user: null;
  session: null;
  messageId?: string;
}

// Identity Linking Types
export interface UserIdentity {
  id: string;
  user_id: string;
  identity_data?: Record<string, unknown>;
  provider: string;
  created_at: string;
  updated_at: string;
}

export interface UserIdentitiesResponse {
  identities: UserIdentity[];
}

export interface LinkIdentityCredentials {
  provider: string;
}

export interface UnlinkIdentityParams {
  identity: UserIdentity;
}

// Reauthenticate Types
export interface ReauthenticateResponse {
  nonce: string;
}

// ID Token Types
export interface SignInWithIdTokenCredentials {
  provider: "google" | "apple";
  token: string;
  nonce?: string;
  options?: {
    captchaToken?: string;
  };
}

// Admin Authentication Types
export interface AdminSetupStatusResponse {
  needs_setup: boolean;
  has_admin: boolean;
}

export interface AdminSetupRequest {
  email: string;
  password: string;
  name: string;
  setup_token: string;
}

export interface AdminUser {
  id: string;
  email: string;
  name: string;
  role: string;
  email_verified: boolean;
  created_at: string;
  updated_at: string;
  last_login_at?: string;
}

export interface AdminAuthResponse {
  user: AdminUser;
  access_token: string;
  refresh_token: string;
  expires_in: number;
}

export interface AdminLoginRequest {
  email: string;
  password: string;
}

export interface AdminRefreshRequest {
  refresh_token: string;
}

export interface AdminRefreshResponse {
  access_token: string;
  refresh_token: string;
  expires_in: number;
  user: AdminUser;
}

export interface AdminMeResponse {
  user: {
    id: string;
    email: string;
    role: string;
  };
}

// User Management Types

/**
 * A user's assignment to a tenant (platform admin view)
 */
export interface TenantAssignment {
  tenant_id: string;
  tenant_name: string;
  tenant_slug: string;
}

/**
 * User with enriched metadata as returned by the admin user management
 * endpoints. Mirrors the Go `auth.EnrichedUser` struct.
 */
export interface EnrichedUser {
  id: string;
  email: string;
  email_verified: boolean;
  role: string;
  /** "email", "invite_pending", or "magic_link" */
  provider: string;
  active_sessions: number;
  /** Timestamp of the last sign-in, or null if the user never signed in */
  last_sign_in: string | null;
  is_locked: boolean;
  user_metadata?: Record<string, unknown> | null;
  app_metadata?: Record<string, unknown> | null;
  created_at: string;
  updated_at: string;
  tenant_assignments?: TenantAssignment[];
}

export interface ListUsersResponse {
  users: EnrichedUser[];
  total: number;
  limit: number;
  offset: number;
}

export interface ListUsersOptions {
  exclude_admins?: boolean;
  search?: string;
  limit?: number;
  offset?: number;
  /** Which user table to query. Only "platform" is recognized by the server; any other value defaults to "app". */
  type?: "app" | "platform";
  /** AbortSignal for caller-requested cancellation of the request */
  signal?: AbortSignal | null;
}

export interface InviteUserRequest {
  email: string;
  role?: string;
  send_email?: boolean;
}

export interface InviteUserResponse {
  user: EnrichedUser;
  invitation_link?: string;
  message: string;
}

export interface UpdateUserRoleRequest {
  role: string;
}

export interface ResetUserPasswordResponse {
  message: string;
}

export interface DeleteUserResponse {
  message: string;
}

// ============================================================================
// Client Keys Management Types
// ============================================================================

export interface ClientKey {
  id: string;
  name: string;
  description?: string;
  key_prefix: string;
  scopes: string[];
  rate_limit_per_minute: number;
  created_at: string;
  updated_at?: string;
  expires_at?: string;
  revoked_at?: string;
  last_used_at?: string;
  user_id: string;
}

export interface CreateClientKeyRequest {
  name: string;
  description?: string;
  scopes: string[];
  rate_limit_per_minute: number;
  expires_at?: string;
}

export interface CreateClientKeyResponse {
  client_key: ClientKey;
  key: string; // Full key - only returned on creation
}

export interface ListClientKeysResponse {
  client_keys: ClientKey[];
  total: number;
}

export interface UpdateClientKeyRequest {
  name?: string;
  description?: string;
  scopes?: string[];
  rate_limit_per_minute?: number;
}

export interface RevokeClientKeyResponse {
  message: string;
}

export interface DeleteClientKeyResponse {
  message: string;
}

// ============================================================================
// client keys Management Types (Deprecated - use Client Keys instead)
// ============================================================================

/** @deprecated Use ClientKey instead */
export type APIKey = ClientKey;

/** @deprecated Use CreateClientKeyRequest instead */
export type CreateAPIKeyRequest = CreateClientKeyRequest;

/** @deprecated Use CreateClientKeyResponse instead */
export type CreateAPIKeyResponse = CreateClientKeyResponse;

/** @deprecated Use ListClientKeysResponse instead */
export type ListAPIKeysResponse = ListClientKeysResponse;

/** @deprecated Use UpdateClientKeyRequest instead */
export type UpdateAPIKeyRequest = UpdateClientKeyRequest;

/** @deprecated Use RevokeClientKeyResponse instead */
export type RevokeAPIKeyResponse = RevokeClientKeyResponse;

/** @deprecated Use DeleteClientKeyResponse instead */
export type DeleteAPIKeyResponse = DeleteClientKeyResponse;

// ============================================================================
// Webhooks Management Types
// ============================================================================

export interface Webhook {
  id: string;
  url: string;
  events: string[];
  secret?: string;
  description?: string;
  is_active: boolean;
  created_at: string;
  updated_at?: string;
  user_id: string;
}

export interface CreateWebhookRequest {
  url: string;
  events: string[];
  description?: string;
  secret?: string;
}

export interface UpdateWebhookRequest {
  url?: string;
  events?: string[];
  description?: string;
  is_active?: boolean;
}

export interface ListWebhooksResponse {
  webhooks: Webhook[];
  total: number;
}

export interface TestWebhookResponse {
  success: boolean;
  status_code?: number;
  response_body?: string;
  error?: string;
}

export interface WebhookDelivery {
  id: string;
  webhook_id: string;
  event: string;
  payload: Record<string, unknown>;
  status_code?: number;
  response_body?: string;
  error?: string;
  created_at: string;
  delivered_at?: string;
}

export interface ListWebhookDeliveriesResponse {
  deliveries: WebhookDelivery[];
}

export interface DeleteWebhookResponse {
  message: string;
}

// ============================================================================
// Invitations Management Types
// ============================================================================

export interface Invitation {
  id: string;
  email: string;
  role: string;
  token?: string; // Only included in certain responses
  invited_by: string;
  accepted_at?: string;
  expires_at: string;
  created_at: string;
  revoked_at?: string;
}

export interface CreateInvitationRequest {
  email: string;
  role: "instance_admin" | "tenant_admin" | "dashboard_user";
  expiry_duration?: number; // Duration in seconds
}

export interface CreateInvitationResponse {
  invitation: Invitation;
  invite_link: string;
  email_sent: boolean;
  email_status?: string;
}

export interface ValidateInvitationResponse {
  valid: boolean;
  invitation?: Invitation;
  error?: string;
}

export interface AcceptInvitationRequest {
  password: string;
  name: string;
}

export interface AcceptInvitationResponse {
  user: AdminUser;
  access_token: string;
  refresh_token: string;
  expires_in: number;
}

export interface ListInvitationsOptions {
  include_accepted?: boolean;
  include_expired?: boolean;
}

export interface ListInvitationsResponse {
  invitations: Invitation[];
}

export interface RevokeInvitationResponse {
  message: string;
}

// ============================================================================
// System Settings Types
// ============================================================================

/**
 * Override information for a setting controlled by environment variable
 */
export interface SettingOverride {
  is_overridden: boolean;
  env_var: string;
}

/**
 * System setting with key-value storage
 */
export interface SystemSetting {
  id: string;
  key: string;
  value: Record<string, unknown>;
  description?: string;
  /** True if this setting is overridden by an environment variable */
  is_overridden?: boolean;
  /** The environment variable name if overridden */
  override_source?: string;
  created_at: string;
  updated_at: string;
}

/**
 * Request to update a system setting
 */
export interface UpdateSystemSettingRequest {
  value: Record<string, unknown>;
  description?: string;
}

/**
 * Response containing all system settings
 */
export interface ListSystemSettingsResponse {
  settings: SystemSetting[];
}

// ============================================================================
// Custom Settings Types
// ============================================================================

/**
 * Custom setting with flexible key-value storage and role-based editing permissions
 */
export interface CustomSetting {
  id: string;
  key: string;
  value: Record<string, unknown>;
  value_type: "string" | "number" | "boolean" | "json";
  description?: string;
  editable_by: string[];
  metadata?: Record<string, unknown>;
  created_by?: string;
  updated_by?: string;
  created_at: string;
  updated_at: string;
}

/**
 * Request to create a custom setting
 */
export interface CreateCustomSettingRequest {
  key: string;
  value: Record<string, unknown>;
  value_type?: "string" | "number" | "boolean" | "json";
  description?: string;
  editable_by?: string[];
  metadata?: Record<string, unknown>;
}

/**
 * Request to update a custom setting
 */
export interface UpdateCustomSettingRequest {
  value: Record<string, unknown>;
  description?: string;
  editable_by?: string[];
  metadata?: Record<string, unknown>;
}

/**
 * Response containing all custom settings
 */
export interface ListCustomSettingsResponse {
  settings: CustomSetting[];
}

/**
 * Metadata for a secret setting (value is never exposed via API)
 * Secret values can only be accessed server-side (in edge functions, jobs, handlers)
 */
export interface SecretSettingMetadata {
  id: string;
  key: string;
  description?: string;
  user_id?: string;
  created_by?: string;
  updated_by?: string;
  created_at: string;
  updated_at: string;
}

/**
 * Request to create a secret setting
 */
export interface CreateSecretSettingRequest {
  key: string;
  value: string;
  description?: string;
}

/**
 * Request to update a secret setting
 */
export interface UpdateSecretSettingRequest {
  value?: string;
  description?: string;
}

// ============================================================================
// User Settings Types (non-encrypted, with system fallback support)
// ============================================================================

/**
 * A user's non-encrypted setting
 * These settings are stored per-user and can be read/written via SDK
 */
export interface UserSetting {
  id: string;
  key: string;
  value: Record<string, unknown>;
  description?: string;
  user_id: string;
  created_at: string;
  updated_at: string;
}

/**
 * A setting with source information (user or system)
 * Returned when fetching a setting with user -> system fallback
 */
export interface UserSettingWithSource {
  key: string;
  value: Record<string, unknown>;
  /** Where the value came from: "user" = user's own setting, "system" = system default */
  source: "user" | "system";
}

/**
 * Request to create or update a user setting
 */
export interface CreateUserSettingRequest {
  value: Record<string, unknown>;
  description?: string;
}

// ============================================================================
// Application Settings Types
// ============================================================================

/**
 * Authentication settings for the application
 */
export interface AuthenticationSettings {
  enable_signup: boolean;
  enable_magic_link: boolean;
  password_min_length: number;
  require_email_verification: boolean;
  password_require_uppercase: boolean;
  password_require_lowercase: boolean;
  password_require_number: boolean;
  password_require_special: boolean;
  session_timeout_minutes: number;
  max_sessions_per_user: number;
}

/**
 * Feature flags for the application
 */
export interface FeatureSettings {
  enable_realtime: boolean;
  enable_storage: boolean;
  enable_functions: boolean;
  enable_ai: boolean;
  enable_jobs: boolean;
  enable_rpc: boolean;
}

/**
 * SMTP email provider configuration
 */
export interface SMTPSettings {
  host: string;
  port: number;
  username: string;
  password: string;
  use_tls: boolean;
}

/**
 * SendGrid email provider configuration
 */
export interface SendGridSettings {
  api_key: string;
}

/**
 * Mailgun email provider configuration
 */
export interface MailgunSettings {
  api_key: string;
  domain: string;
  eu_region: boolean;
}

/**
 * AWS SES email provider configuration
 */
export interface SESSettings {
  access_key_id: string;
  secret_access_key: string;
  region: string;
}

/**
 * Email configuration settings
 */
export interface EmailSettings {
  enabled: boolean;
  provider: "smtp" | "sendgrid" | "mailgun" | "ses";
  from_address?: string;
  from_name?: string;
  reply_to_address?: string;
  smtp?: SMTPSettings;
  sendgrid?: SendGridSettings;
  mailgun?: MailgunSettings;
  ses?: SESSettings;
}

/**
 * Security settings for the application
 */
export interface SecuritySettings {
  enable_global_rate_limit: boolean;
}

/**
 * Indicates which settings are overridden by environment variables (read-only)
 */
export interface SettingOverrides {
  authentication?: Record<string, boolean>;
  features?: Record<string, boolean>;
  email?: Record<string, boolean>;
  security?: Record<string, boolean>;
}

/**
 * Complete application settings structure
 */
export interface AppSettings {
  authentication: AuthenticationSettings;
  features: FeatureSettings;
  email: EmailSettings;
  security: SecuritySettings;
  /** Settings overridden by environment variables (read-only, cannot be modified via API) */
  overrides?: SettingOverrides;
}

/**
 * Request to update application settings
 * All fields are optional for partial updates
 */
export interface UpdateAppSettingsRequest {
  authentication?: Partial<AuthenticationSettings>;
  features?: Partial<FeatureSettings>;
  email?: Partial<EmailSettings>;
  security?: Partial<SecuritySettings>;
}

// ============================================================================
// Email Template Types
// ============================================================================

/**
 * Email template type
 */
export type EmailTemplateType =
  "magic_link" | "verify_email" | "reset_password" | "invite_user";

/**
 * Email template structure
 */
export interface EmailTemplate {
  id: string;
  template_type: EmailTemplateType;
  subject: string;
  html_body: string;
  text_body?: string;
  is_custom: boolean;
  created_at: string;
  updated_at: string;
}

/**
 * Request to update an email template
 */
export interface UpdateEmailTemplateRequest {
  subject: string;
  html_body: string;
  text_body?: string;
}

/**
 * Request to test an email template
 */
export interface TestEmailTemplateRequest {
  recipient_email: string;
}

/**
 * Response when listing email templates
 */
export interface ListEmailTemplatesResponse {
  templates: EmailTemplate[];
}

// ============================================================================
// Email Provider Settings Types (Admin API)
// ============================================================================

/**
 * Override information for a setting controlled by environment variable
 */
export interface EmailSettingOverride {
  is_overridden: boolean;
  env_var: string;
}

/**
 * Email provider settings response from /api/v1/admin/email/settings
 *
 * This is the flat structure returned by the admin API, which differs from
 * the nested EmailSettings structure used in AppSettings.
 */
export interface EmailProviderSettings {
  enabled: boolean;
  provider: "smtp" | "sendgrid" | "mailgun" | "ses";
  from_address: string;
  from_name: string;

  // SMTP settings
  smtp_host: string;
  smtp_port: number;
  smtp_username: string;
  smtp_password_set: boolean; // true if password is configured (never returns actual value)
  smtp_tls: boolean;

  // SendGrid
  sendgrid_api_key_set: boolean; // true if API key is configured

  // Mailgun
  mailgun_api_key_set: boolean; // true if API key is configured
  mailgun_domain: string;

  // AWS SES
  ses_access_key_set: boolean; // true if access key is configured
  ses_secret_key_set: boolean; // true if secret key is configured
  ses_region: string;

  /** Settings overridden by environment variables */
  _overrides: Record<string, EmailSettingOverride>;
}

/**
 * Tenant-level email provider settings with source information
 *
 * Extends EmailProviderSettings with per-field source tracking,
 * showing whether each value comes from instance, tenant, config, or default.
 */
export interface TenantEmailProviderSettings extends EmailProviderSettings {
  /** Source of each field: "instance" | "tenant" | "config" | "default" */
  _sources: Record<string, string>;
}

/**
 * Request to update email provider settings
 *
 * All fields are optional - only provided fields will be updated.
 * Secret fields (passwords, client keys) are only updated if provided.
 */
export interface UpdateEmailProviderSettingsRequest {
  enabled?: boolean;
  provider?: "smtp" | "sendgrid" | "mailgun" | "ses";
  from_address?: string;
  from_name?: string;

  // SMTP settings
  smtp_host?: string;
  smtp_port?: number;
  smtp_username?: string;
  smtp_password?: string; // Only set if changing
  smtp_tls?: boolean;

  // SendGrid
  sendgrid_api_key?: string; // Only set if changing

  // Mailgun
  mailgun_api_key?: string; // Only set if changing
  mailgun_domain?: string;

  // AWS SES
  ses_access_key?: string; // Only set if changing
  ses_secret_key?: string; // Only set if changing
  ses_region?: string;
}

/**
 * Response from testing email settings
 */
export interface TestEmailSettingsResponse {
  success: boolean;
  message: string;
}

// ============================================================================
// OAuth Provider Configuration Types
// ============================================================================

/**
 * OAuth provider configuration
 */
export interface OAuthProvider {
  id: string;
  provider_name: string;
  display_name: string;
  enabled: boolean;
  client_id: string;
  client_secret?: string; // Only included in certain responses
  redirect_url: string; // First entry of redirect_urls (backward compat)
  redirect_urls: string[]; // Full redirect URL allowlist
  scopes: string[];
  is_custom: boolean;
  authorization_url?: string;
  token_url?: string;
  user_info_url?: string;
  created_at: string;
  updated_at: string;
}

/**
 * Request to create a new OAuth provider
 */
export interface CreateOAuthProviderRequest {
  provider_name: string;
  display_name: string;
  enabled: boolean;
  client_id: string;
  client_secret: string;
  /** @deprecated Use redirect_urls instead; treated as a single-element list */
  redirect_url?: string;
  redirect_urls?: string[]; // Takes precedence over redirect_url
  scopes: string[];
  is_custom: boolean;
  authorization_url?: string;
  token_url?: string;
  user_info_url?: string;
}

/**
 * Response after creating an OAuth provider
 */
export interface CreateOAuthProviderResponse {
  success: boolean;
  id: string;
  provider: string;
  message: string;
  created_at: string;
  updated_at: string;
}

/**
 * Request to update an OAuth provider
 */
export interface UpdateOAuthProviderRequest {
  display_name?: string;
  enabled?: boolean;
  client_id?: string;
  client_secret?: string;
  /** @deprecated Use redirect_urls instead; sets the list to a single value */
  redirect_url?: string;
  redirect_urls?: string[]; // Replaces the full list; takes precedence over redirect_url
  scopes?: string[];
  authorization_url?: string;
  token_url?: string;
  user_info_url?: string;
}

/**
 * Response after updating an OAuth provider
 */
export interface UpdateOAuthProviderResponse {
  success: boolean;
  message: string;
}

/**
 * Response after deleting an OAuth provider
 */
export interface DeleteOAuthProviderResponse {
  success: boolean;
  message: string;
}

/**
 * Response for listing OAuth providers
 */
export interface ListOAuthProvidersResponse {
  providers: OAuthProvider[];
}

/**
 * Authentication settings configuration
 */
export interface AuthSettings {
  enable_signup: boolean;
  require_email_verification: boolean;
  enable_magic_link: boolean;
  password_min_length: number;
  password_require_uppercase: boolean;
  password_require_lowercase: boolean;
  password_require_number: boolean;
  password_require_special: boolean;
  session_timeout_minutes: number;
  max_sessions_per_user: number;
  disable_dashboard_password_login: boolean;
  disable_app_password_login: boolean;
  /** Settings overridden by environment variables (read-only, cannot be modified via API) */
  _overrides?: Record<string, SettingOverride>;
}

/**
 * Request to update authentication settings
 */
export interface UpdateAuthSettingsRequest {
  enable_signup?: boolean;
  require_email_verification?: boolean;
  enable_magic_link?: boolean;
  password_min_length?: number;
  password_require_uppercase?: boolean;
  password_require_lowercase?: boolean;
  password_require_number?: boolean;
  password_require_special?: boolean;
  session_timeout_minutes?: number;
  max_sessions_per_user?: number;
  disable_dashboard_password_login?: boolean;
  disable_app_password_login?: boolean;
}

/**
 * Response after updating authentication settings
 */
export interface UpdateAuthSettingsResponse {
  success: boolean;
  message: string;
}

// ============================================================================
// DDL (Data Definition Language) Types
// ============================================================================

/**
 * Column definition for creating a table
 */
export interface CreateColumnRequest {
  name: string;
  type: string;
  nullable?: boolean;
  primaryKey?: boolean;
  defaultValue?: string;
}

/**
 * Request to create a new database schema
 */
export interface CreateSchemaRequest {
  name: string;
}

/**
 * Response after creating a schema
 */
export interface CreateSchemaResponse {
  message: string;
  schema: string;
}

/**
 * Request to create a new table
 */
export interface CreateTableRequest {
  schema: string;
  name: string;
  columns: CreateColumnRequest[];
}

/**
 * Response after creating a table
 */
export interface CreateTableResponse {
  message: string;
  schema: string;
  table: string;
}

/**
 * Response after deleting a table
 */
export interface DeleteTableResponse {
  message: string;
}

/**
 * Database schema information
 */
export interface Schema {
  name: string;
  owner?: string;
}

/**
 * Response for listing schemas
 */
export interface ListSchemasResponse {
  schemas: Schema[];
}

// ============================================================================
// JSONB Schema Types
// ============================================================================

/**
 * Property definition within a JSONB schema
 */
export interface JSONBProperty {
  /** Property type (string, number, boolean, object, array, null) */
  type: string;
  /** Human-readable description of the property */
  description?: string;
  /** Nested properties for object types */
  properties?: Record<string, JSONBProperty>;
  /** Item schema for array types */
  items?: JSONBProperty;
}

/**
 * Schema definition for a JSONB column
 * Allows AI agents to understand the structure of JSONB data
 */
export interface JSONBSchema {
  /** Map of property names to their definitions */
  properties?: Record<string, JSONBProperty>;
  /** List of required property names */
  required?: string[];
}

/**
 * Table column information
 */
export interface Column {
  name: string;
  type: string;
  nullable: boolean;
  default_value?: string;
  is_primary_key?: boolean;
  /** Column description from PostgreSQL comment */
  description?: string;
  /** JSONB schema if this is a JSONB/JSON column with schema annotation */
  jsonb_schema?: JSONBSchema;
}

/**
 * Database table information
 */
export interface Table {
  schema: string;
  name: string;
  columns?: Column[];
}

/**
 * Response for listing tables
 */
export interface ListTablesResponse {
  tables: Table[];
}

// ============================================================================
// User Impersonation Types
// ============================================================================

/**
 * Impersonation type
 */
export type ImpersonationType = "user" | "anon" | "service";

/**
 * Target user information for impersonation
 */
export interface ImpersonationTargetUser {
  id: string;
  email: string;
  role: string;
}

/**
 * Impersonation session information
 */
export interface ImpersonationSession {
  id: string;
  admin_user_id: string;
  target_user_id: string | null;
  impersonation_type: ImpersonationType;
  target_role: string;
  reason: string;
  started_at: string;
  ended_at: string | null;
  is_active: boolean;
  ip_address: string | null;
  user_agent: string | null;
}

/**
 * Request to start impersonating a specific user
 */
export interface ImpersonateUserRequest {
  target_user_id: string;
  reason: string;
}

/**
 * Request to start impersonating as anonymous user
 */
export interface ImpersonateAnonRequest {
  reason: string;
}

/**
 * Request to start impersonating with service role
 */
export interface ImpersonateServiceRequest {
  reason: string;
}

/**
 * Response after starting impersonation
 */
export interface StartImpersonationResponse {
  session: ImpersonationSession;
  target_user: ImpersonationTargetUser | null;
  access_token: string;
  refresh_token: string;
  expires_in: number;
}

/**
 * Response after stopping impersonation
 */
export interface StopImpersonationResponse {
  success: boolean;
  message: string;
}

/**
 * Response for getting current impersonation session
 */
export interface GetImpersonationResponse {
  session: ImpersonationSession | null;
  target_user: ImpersonationTargetUser | null;
}

/**
 * Options for listing impersonation sessions
 */
export interface ListImpersonationSessionsOptions {
  limit?: number;
  offset?: number;
  admin_user_id?: string;
  target_user_id?: string;
  impersonation_type?: ImpersonationType;
  is_active?: boolean;
}

/**
 * Response for listing impersonation sessions
 */
export interface ListImpersonationSessionsResponse {
  sessions: ImpersonationSession[];
  total: number;
}

// ============================================================================
// Image Transform Types
// ============================================================================

/**
 * Fit mode for image transformations
 * - cover: Resize to cover target dimensions, cropping if needed (default)
 * - contain: Resize to fit within target dimensions, letterboxing if needed
 * - fill: Stretch to exactly fill target dimensions
 * - inside: Resize to fit within target, only scale down
 * - outside: Resize to be at least as large as target
 */
export type ImageFitMode = "cover" | "contain" | "fill" | "inside" | "outside";

/**
 * Output format for image transformations
 */
export type ImageFormat = "webp" | "jpg" | "png" | "avif";

/**
 * Options for on-the-fly image transformations
 * Applied to storage downloads via query parameters
 */
export interface TransformOptions {
  /** Target width in pixels (0 or undefined = auto based on height) */
  width?: number;
  /** Target height in pixels (0 or undefined = auto based on width) */
  height?: number;
  /** Output format (defaults to original format) */
  format?: ImageFormat;
  /** Output quality 1-100 (default: 80) */
  quality?: number;
  /** How to fit the image within target dimensions (default: cover) */
  fit?: ImageFitMode;
}

// ============================================================================
// CAPTCHA Types
// ============================================================================

/**
 * CAPTCHA provider types supported by Fluxbase
 * - hcaptcha: Privacy-focused visual challenge
 * - recaptcha_v3: Google's invisible risk-based CAPTCHA
 * - turnstile: Cloudflare's invisible CAPTCHA
 * - cap: Self-hosted proof-of-work CAPTCHA (https://capjs.js.org/)
 */
export type CaptchaProvider = "hcaptcha" | "recaptcha_v3" | "turnstile" | "cap";

/**
 * Public CAPTCHA configuration returned from the server
 * Used by clients to know which CAPTCHA provider to load
 */
export interface CaptchaConfig {
  /** Whether CAPTCHA is enabled */
  enabled: boolean;
  /** CAPTCHA provider name */
  provider?: CaptchaProvider;
  /** Public site key for the CAPTCHA widget (hcaptcha, recaptcha, turnstile) */
  site_key?: string;
  /** Endpoints that require CAPTCHA verification */
  endpoints?: string[];
  /** Cap server URL - only present when provider is 'cap' */
  cap_server_url?: string;
}

/**
 * Request for pre-flight CAPTCHA check (adaptive trust)
 * Use this to determine if CAPTCHA is required before attempting auth
 */
export interface CaptchaCheckRequest {
  /** Endpoint to check: signup, login, password_reset, magic_link */
  endpoint: "signup" | "login" | "password_reset" | "magic_link";
  /** Email address for trust lookup (optional) */
  email?: string;
  /** Device fingerprint for trust tracking (optional) */
  deviceFingerprint?: string;
  /** Trust token from a previous CAPTCHA verification (optional) */
  trustToken?: string;
}

/**
 * Response from pre-flight CAPTCHA check
 * Contains whether CAPTCHA is required and challenge tracking info
 */
export interface CaptchaCheckResponse {
  /** Whether CAPTCHA verification is required */
  captcha_required: boolean;
  /** Reason for the decision (e.g., "trusted", "new_ip_address", "sensitive_action") */
  reason?: string;
  /** Trust score (0-100, higher means more trusted) */
  trust_score?: number;
  /** CAPTCHA provider (only if captcha_required=true) */
  provider?: CaptchaProvider;
  /** Public site key for CAPTCHA widget (only if captcha_required=true) */
  site_key?: string;
  /** Challenge ID to include in auth request */
  challenge_id: string;
  /** When the challenge expires (ISO 8601 format) */
  expires_at: string;
}

/**
 * Public OAuth provider information
 */
export interface OAuthProviderPublic {
  /** Provider identifier (e.g., "google", "github") */
  provider: string;
  /** Display name for UI */
  display_name: string;
  /** Authorization URL to initiate OAuth flow */
  authorize_url: string;
}

/**
 * Public SAML provider information (for auth config response)
 */
export interface SAMLProviderInfo {
  /** Provider identifier */
  provider: string;
  /** Display name for UI */
  display_name: string;
}

/**
 * Comprehensive authentication configuration
 * Returns all public auth settings from the server
 */
export interface AuthConfig {
  /** Whether user signup is enabled */
  signup_enabled: boolean;
  /** Whether email verification is required after signup */
  require_email_verification: boolean;
  /** Whether magic link authentication is enabled */
  magic_link_enabled: boolean;
  /** Whether password login is enabled for app users */
  password_login_enabled: boolean;
  /** Whether MFA/2FA is available (always true, users opt-in) */
  mfa_available: boolean;
  /** Minimum password length requirement */
  password_min_length: number;
  /** Whether passwords must contain uppercase letters */
  password_require_uppercase: boolean;
  /** Whether passwords must contain lowercase letters */
  password_require_lowercase: boolean;
  /** Whether passwords must contain numbers */
  password_require_number: boolean;
  /** Whether passwords must contain special characters */
  password_require_special: boolean;
  /** Available OAuth providers for authentication */
  oauth_providers: OAuthProviderPublic[];
  /** Available SAML providers for enterprise SSO */
  saml_providers: SAMLProviderInfo[];
  /** CAPTCHA configuration */
  captcha: CaptchaConfig | null;
  /**
   * Publishable anon key for this instance (same key the web app exposes to
   * browsers). Lets native clients connect without manual key entry.
   * Omitted by servers that don't publish it.
   */
  anon_key?: string;
}

// ============================================================================
// Auth State Change Types
// ============================================================================

/**
 * Auth state change events
 */
export type AuthChangeEvent =
  | "SIGNED_IN"
  | "SIGNED_OUT"
  | "TOKEN_REFRESHED"
  | "USER_UPDATED"
  | "PASSWORD_RECOVERY"
  | "MFA_CHALLENGE_VERIFIED";

/**
 * Callback for auth state changes
 */
export type AuthStateChangeCallback = (
  event: AuthChangeEvent,
  session: AuthSession | null,
) => void;

/**
 * Subscription object returned by onAuthStateChange
 */
export interface AuthSubscription {
  /**
   * Unsubscribe from auth state changes
   */
  unsubscribe: () => void;
}

/**
 * Options for invoking an edge function
 */
export interface FunctionInvokeOptions {
  /**
   * Request body to send to the function
   */
  body?: unknown;

  /**
   * Custom headers to include in the request
   */
  headers?: Record<string, string>;

  /**
   * HTTP method to use
   * @default 'POST'
   */
  method?: "GET" | "POST" | "PUT" | "DELETE" | "PATCH";

  /**
   * Namespace of the function to invoke
   * If not provided, the first function with the given name is used (alphabetically by namespace)
   */
  namespace?: string;

  /**
   * AbortSignal for caller-requested cancellation (e.g. TanStack Query's
   * queryFn signal). Composed with the per-request timeout: whichever fires
   * first cancels the request. A caller abort rejects with a distinguishable
   * error (the signal's Error reason rethrown as-is, or name "AbortError")
   * instead of the 408 "Request timeout" FluxbaseError the timeout produces.
   */
  signal?: AbortSignal | null;
}

/**
 * Edge function metadata
 */
export interface EdgeFunction {
  id: string;
  name: string;
  namespace: string;
  description?: string;
  code: string;
  version: number;
  enabled: boolean;
  timeout_seconds: number;
  memory_limit_mb: number;
  allow_net: boolean;
  allow_env: boolean;
  allow_read: boolean;
  allow_write: boolean;
  allow_unauthenticated: boolean;
  cron_schedule?: string;
  created_at: string;
  updated_at: string;
  created_by?: string;
}

/**
 * Request to create a new edge function
 */
export interface CreateFunctionRequest {
  name: string;
  description?: string;
  code: string;
  enabled?: boolean;
  timeout_seconds?: number;
  memory_limit_mb?: number;
  allow_net?: boolean;
  allow_env?: boolean;
  allow_read?: boolean;
  allow_write?: boolean;
  allow_unauthenticated?: boolean;
  cron_schedule?: string;
}

/**
 * Request to update an existing edge function
 */
export interface UpdateFunctionRequest {
  description?: string;
  code?: string;
  enabled?: boolean;
  timeout_seconds?: number;
  memory_limit_mb?: number;
  allow_net?: boolean;
  allow_env?: boolean;
  allow_read?: boolean;
  allow_write?: boolean;
  allow_unauthenticated?: boolean;
  cron_schedule?: string;
}

/**
 * Edge function execution record
 */
export interface EdgeFunctionExecution {
  id: string;
  function_id: string;
  trigger_type: string;
  status: "success" | "error";
  status_code?: number;
  duration_ms?: number;
  result?: string;
  logs?: string;
  error_message?: string;
  executed_at: string;
  completed_at?: string;
}

/**
 * Function specification for bulk sync operations
 */
export interface FunctionSpec {
  name: string;
  description?: string;
  code: string;
  /** If true, code is already bundled and server will skip bundling */
  is_pre_bundled?: boolean;
  /** Original source code (for debugging when pre-bundled) */
  original_code?: string;
  /** Source directory for resolving relative imports during bundling (used by syncWithBundling) */
  sourceDir?: string;
  /** Additional paths to search for node_modules during bundling (used by syncWithBundling) */
  nodePaths?: string[];
  enabled?: boolean;
  timeout_seconds?: number;
  memory_limit_mb?: number;
  allow_net?: boolean;
  allow_env?: boolean;
  allow_read?: boolean;
  allow_write?: boolean;
  allow_unauthenticated?: boolean;
  is_public?: boolean;
  cron_schedule?: string;
}

/**
 * Options for syncing functions
 */
export interface SyncFunctionsOptions {
  /** Namespace to sync functions to (defaults to "default") */
  namespace?: string;
  /** Functions to sync */
  functions: FunctionSpec[];
  /** Options for sync operation */
  options?: {
    /** Delete functions in namespace that are not in the sync payload */
    delete_missing?: boolean;
    /** Preview changes without applying them */
    dry_run?: boolean;
  };
}

/**
 * Sync operation error details
 */
export interface SyncError {
  /** Name of the function that failed */
  function: string;
  /** Error message */
  error: string;
  /** Operation that failed */
  action: "create" | "update" | "delete" | "bundle";
}

/**
 * Result of a function sync operation
 */
export interface SyncFunctionsResult {
  /** Status message */
  message: string;
  /** Namespace that was synced */
  namespace: string;
  /** Summary counts */
  summary: {
    created: number;
    updated: number;
    deleted: number;
    unchanged: number;
    errors: number;
  };
  /** Detailed results */
  details: {
    created: string[];
    updated: string[];
    deleted: string[];
    unchanged: string[];
  };
  /** Errors encountered */
  errors: SyncError[];
  /** Whether this was a dry run */
  dry_run: boolean;
}

// ============================================================================
// Background Jobs Types
// ============================================================================

/**
 * Job function metadata
 */
export interface JobFunction {
  id: string;
  name: string;
  namespace: string;
  description?: string;
  code?: string;
  original_code?: string;
  is_bundled: boolean;
  bundle_error?: string;
  enabled: boolean;
  schedule?: string;
  timeout_seconds: number;
  memory_limit_mb: number;
  max_retries: number;
  progress_timeout_seconds: number;
  allow_net: boolean;
  allow_env: boolean;
  allow_read: boolean;
  allow_write: boolean;
  require_role?: string;
  version: number;
  created_by?: string;
  created_at: string;
  updated_at: string;
}

/**
 * Request to create a new job function
 */
export interface CreateJobFunctionRequest {
  name: string;
  namespace?: string;
  description?: string;
  code: string;
  enabled?: boolean;
  schedule?: string;
  timeout_seconds?: number;
  memory_limit_mb?: number;
  max_retries?: number;
  progress_timeout_seconds?: number;
  allow_net?: boolean;
  allow_env?: boolean;
  allow_read?: boolean;
  allow_write?: boolean;
  require_role?: string;
}

/**
 * Request to update an existing job function
 */
export interface UpdateJobFunctionRequest {
  description?: string;
  code?: string;
  enabled?: boolean;
  schedule?: string;
  timeout_seconds?: number;
  memory_limit_mb?: number;
  max_retries?: number;
  progress_timeout_seconds?: number;
  allow_net?: boolean;
  allow_env?: boolean;
  allow_read?: boolean;
  allow_write?: boolean;
  require_role?: string;
}

/**
 * Job execution status
 */
export type JobStatus =
  "pending" | "running" | "completed" | "failed" | "cancelled" | "timeout";

/**
 * Job execution record
 */
export interface Job {
  id: string;
  namespace: string;
  job_function_id?: string;
  job_name: string;
  status: JobStatus;
  payload?: unknown;
  result?: unknown;
  error?: string;
  logs?: string;
  priority: number;
  max_duration_seconds?: number;
  progress_timeout_seconds?: number;
  progress_percent?: number;
  progress_message?: string;
  progress_data?: unknown;
  max_retries: number;
  retry_count: number;
  worker_id?: string;
  created_by?: string;
  user_role?: string;
  user_email?: string;
  created_at: string;
  started_at?: string;
  completed_at?: string;
  scheduled_at?: string;
  last_progress_at?: string;
  /** Estimated completion time (computed, only for running jobs with progress > 0) */
  estimated_completion_at?: string;
  /** Estimated seconds remaining (computed, only for running jobs with progress > 0) */
  estimated_seconds_left?: number;
}

/**
 * User context for submitting jobs on behalf of another user.
 * Only available when using service_role authentication.
 */
export interface OnBehalfOf {
  /** User ID (UUID) to submit the job as */
  user_id: string;
  /** Optional email address of the user */
  user_email?: string;
  /** Optional role of the user (defaults to "authenticated") */
  user_role?: string;
}

/**
 * Request to submit a new job
 */
export interface SubmitJobRequest {
  job_name: string;
  namespace?: string;
  payload?: unknown;
  priority?: number;
  scheduled?: string;
  /**
   * Submit job on behalf of another user.
   * Only available when using service_role authentication.
   * The job will be created with the specified user's identity,
   * allowing them to see the job and its logs via RLS.
   */
  on_behalf_of?: OnBehalfOf;
}

/**
 * Job statistics
 */
export interface JobStats {
  namespace?: string;
  pending: number;
  running: number;
  completed: number;
  failed: number;
  cancelled: number;
  total: number;
}

/**
 * Job worker information
 */
export interface JobWorker {
  id: string;
  hostname: string;
  status: "active" | "idle" | "dead";
  current_jobs: number;
  total_completed: number;
  started_at: string;
  last_heartbeat_at: string;
}

/**
 * Job function specification for sync operations
 */
export interface JobFunctionSpec {
  name: string;
  description?: string;
  code: string;
  /** If true, code is already bundled and server will skip bundling */
  is_pre_bundled?: boolean;
  /** Original source code (for debugging when pre-bundled) */
  original_code?: string;
  /** Source directory for resolving relative imports during bundling (used by syncWithBundling) */
  sourceDir?: string;
  /** Additional paths to search for node_modules during bundling (used by syncWithBundling) */
  nodePaths?: string[];
  enabled?: boolean;
  schedule?: string;
  timeout_seconds?: number;
  memory_limit_mb?: number;
  max_retries?: number;
  progress_timeout_seconds?: number;
  allow_net?: boolean;
  allow_env?: boolean;
  allow_read?: boolean;
  allow_write?: boolean;
  require_role?: string;
}

/**
 * Options for syncing job functions
 */
export interface SyncJobsOptions {
  namespace: string;
  functions?: JobFunctionSpec[];
  options?: {
    delete_missing?: boolean;
    dry_run?: boolean;
  };
}

/**
 * Result of a job sync operation
 */
export interface SyncJobsResult {
  message: string;
  namespace: string;
  summary: {
    created: number;
    updated: number;
    deleted: number;
    unchanged: number;
    errors: number;
  };
  details: {
    created: string[];
    updated: string[];
    deleted: string[];
    unchanged: string[];
  };
  errors: SyncError[];
  dry_run: boolean;
}

// ============================================================================
// Database Migrations Types
// ============================================================================

/**
 * Database migration metadata
 */
export interface Migration {
  id: string;
  namespace: string;
  name: string;
  description?: string;
  up_sql: string;
  down_sql?: string;
  version: number;
  status: "pending" | "applied" | "failed" | "rolled_back";
  created_by?: string;
  applied_by?: string;
  created_at: string;
  updated_at: string;
  applied_at?: string;
  rolled_back_at?: string;
}

/**
 * Request to create a new migration
 */
export interface CreateMigrationRequest {
  namespace?: string;
  name: string;
  description?: string;
  up_sql: string;
  down_sql?: string;
}

/**
 * Request to update a migration (only if pending)
 */
export interface UpdateMigrationRequest {
  description?: string;
  up_sql?: string;
  down_sql?: string;
}

/**
 * Migration execution record (audit log)
 */
export interface MigrationExecution {
  id: string;
  migration_id: string;
  action: "apply" | "rollback";
  status: "success" | "failed";
  duration_ms?: number;
  error_message?: string;
  logs?: string;
  executed_at: string;
  executed_by?: string;
}

/**
 * Request to apply a migration
 */
export interface ApplyMigrationRequest {
  namespace?: string;
}

/**
 * Request to rollback a migration
 */
export interface RollbackMigrationRequest {
  namespace?: string;
}

/**
 * Request to apply pending migrations
 */
export interface ApplyPendingRequest {
  namespace?: string;
}

/**
 * Options for syncing migrations
 */
export interface SyncMigrationsOptions {
  /** Update pending migrations if SQL content changed */
  update_if_changed?: boolean;
  /** Automatically apply new migrations after sync */
  auto_apply?: boolean;
  /** Preview changes without applying them */
  dry_run?: boolean;
}

/**
 * Result of a migration sync operation
 */
export interface SyncMigrationsResult {
  /** Status message */
  message: string;
  /** Namespace that was synced */
  namespace: string;
  /** Summary counts */
  summary: {
    created: number;
    updated: number;
    unchanged: number;
    skipped: number;
    applied: number;
    errors: number;
  };
  /** Detailed results */
  details: {
    created: string[];
    updated: string[];
    unchanged: string[];
    skipped: string[];
    applied: string[];
    errors: string[];
  };
  /** Whether this was a dry run */
  dry_run: boolean;
  /** Warning messages */
  warnings?: string[];
}

// ============================================================================
// AI Chatbot Types
// ============================================================================

/**
 * AI provider type
 */
export type AIProviderType = "openai" | "azure" | "ollama" | "anthropic";

/**
 * Tool integration type — categorizes what kind of external tool the
 * integration provides. Stored in `tool_integrations.integration_type`.
 */
export type IntegrationType = "web_search" | "fetch_url";

/**
 * Tool integration provider — identifies the specific service within
 * an integration type. E.g., for web_search: tavily, searxng.
 */
export type IntegrationProvider =
  "tavily" | "searxng" | "brave" | "jina" | "singlefetch";

/**
 * Tool integration configuration. Mirrors the server-side
 * `tool_integrations` table shape. Secrets in `config` (e.g., api_key)
 * are masked to "***masked***" on read; updates that pass the mask value
 * back preserve the existing encrypted value.
 */
export interface ToolIntegration {
  id: string;
  name: string;
  integration_type: IntegrationType;
  provider: IntegrationProvider;
  /** Provider-specific config. api_key is masked on read. */
  config: Record<string, string>;
  enabled: boolean;
  is_default: boolean;
  /** True when configured via env/YAML (read-only in the UI). */
  from_config?: boolean;
  read_only?: boolean;
  /** Result of the most recent test-connection call, if any. */
  last_tested_at?: string;
  last_test_status?: "ok" | "failed";
  last_test_error?: string;
  created_at: string;
  updated_at: string;
  created_by?: string;
}

/**
 * Request shape for creating a tool integration.
 */
export interface CreateToolIntegrationRequest {
  name: string;
  integration_type: IntegrationType;
  provider: IntegrationProvider;
  config?: Record<string, string>;
  enabled?: boolean;
  is_default?: boolean;
}

/**
 * Request shape for updating a tool integration. All fields optional.
 * Updates that pass config.api_key = "***masked***" preserve the
 * existing encrypted value rather than overwriting it.
 */
export interface UpdateToolIntegrationRequest {
  name?: string;
  config?: Record<string, string>;
  enabled?: boolean;
  is_default?: boolean;
}

/**
 * Response from POST /api/v1/admin/ai/integrations/:id/test
 */
export interface TestToolIntegrationResult {
  status: "ok" | "failed";
  last_tested_at: string;
  error?: string;
}

/**
 * AI provider configuration
 */
export interface AIProvider {
  id: string;
  name: string;
  display_name: string;
  provider_type: AIProviderType;
  is_default: boolean;
  /** When true, this provider is explicitly used for embeddings. null means auto (follow default provider) */
  use_for_embeddings: boolean | null;
  /** Embedding model for this provider. null means use provider-specific default */
  embedding_model: string | null;
  enabled: boolean;
  config: Record<string, string>;
  /** True if provider was configured via environment variables or fluxbase.yaml */
  from_config?: boolean;
  /** @deprecated Use from_config instead */
  read_only?: boolean;
  created_at: string;
  updated_at: string;
}

/**
 * Request to create an AI provider
 * Note: config values can be strings, numbers, or booleans - they will be converted to strings automatically
 */
export interface CreateAIProviderRequest {
  name: string;
  display_name: string;
  provider_type: AIProviderType;
  is_default?: boolean;
  enabled?: boolean;
  /** Embedding model for this provider. null or omit to use provider-specific default */
  embedding_model?: string | null;
  config: Record<string, string | number | boolean>;
}

/**
 * Request to update an AI provider
 * Note: config values can be strings, numbers, or booleans - they will be converted to strings automatically
 */
export interface UpdateAIProviderRequest {
  display_name?: string;
  config?: Record<string, string | number | boolean>;
  enabled?: boolean;
  /** Embedding model for this provider. null to reset to provider-specific default */
  embedding_model?: string | null;
}

/**
 * AI chatbot summary (list view)
 */
export interface AIChatbotSummary {
  id: string;
  name: string;
  namespace: string;
  description?: string;
  enabled: boolean;
  is_public: boolean;
  allowed_tables: string[];
  allowed_operations: string[];
  allowed_schemas: string[];
  version: number;
  source: string;
  created_at: string;
  updated_at: string;
}

/**
 * AI chatbot full details
 */
export interface AIChatbot extends AIChatbotSummary {
  code: string;
  original_code?: string;
  max_tokens: number;
  temperature: number;
  provider_id?: string;
  persist_conversations: boolean;
  conversation_ttl_hours: number;
  max_conversation_turns: number;
  rate_limit_per_minute: number;
  daily_request_limit: number;
  daily_token_budget: number;
  allow_unauthenticated: boolean;
}

/**
 * Chatbot specification for sync operations
 */
export interface ChatbotSpec {
  name: string;
  description?: string;
  code: string;
  original_code?: string;
  is_pre_bundled?: boolean;
  enabled?: boolean;
  allowed_tables?: string[];
  allowed_operations?: string[];
  allowed_schemas?: string[];
  max_tokens?: number;
  temperature?: number;
  persist_conversations?: boolean;
  conversation_ttl_hours?: number;
  max_conversation_turns?: number;
  rate_limit_per_minute?: number;
  daily_request_limit?: number;
  daily_token_budget?: number;
  allow_unauthenticated?: boolean;
  is_public?: boolean;
}

/**
 * Options for syncing chatbots
 */
export interface SyncChatbotsOptions {
  namespace?: string;
  chatbots?: ChatbotSpec[];
  options?: {
    delete_missing?: boolean;
    dry_run?: boolean;
  };
}

/**
 * Result of a chatbot sync operation
 */
export interface SyncChatbotsResult {
  message: string;
  namespace: string;
  summary: {
    created: number;
    updated: number;
    deleted: number;
    unchanged: number;
    errors: number;
  };
  details: {
    created: string[];
    updated: string[];
    deleted: string[];
    unchanged: string[];
  };
  errors: SyncError[];
  dry_run: boolean;
}

/**
 * Response from chatbot lookup by name (smart namespace resolution)
 */
export interface AIChatbotLookupResponse {
  /** The chatbot if found (unique or resolved from default namespace) */
  chatbot?: AIChatbotSummary;
  /** True if multiple chatbots with this name exist in different namespaces */
  ambiguous: boolean;
  /** List of namespaces where the chatbot exists (when ambiguous) */
  namespaces?: string[];
  /** Error message if lookup failed */
  error?: string;
}

/**
 * AI chat message role
 */
export type AIChatMessageRole = "user" | "assistant" | "system" | "tool";

/**
 * AI chat message for WebSocket
 */
export interface AIChatClientMessage {
  type: "start_chat" | "message" | "cancel" | "confirm";
  chatbot?: string;
  namespace?: string;
  conversation_id?: string;
  content?: string;
  impersonate_user_id?: string; // Admin-only: test as this user
  /**
   * Optional page context for page-aware chatbots (Level 2 page profiles).
   * Sent per-message; the supervisor looks up the matching PageProfile
   * (if any) and uses it to bias routing and override per-page config.
   * Missing or unknown values fall back to the chatbot's global config.
   */
  page_context?: string;
  /**
   * Answer to a confirmation_required event: the id from the event and
   * whether the user approves the tool call it described. Chatbots with
   * @fluxbase:confirm-actions ask before a write runs.
   */
  confirmation_id?: string;
  approve?: boolean;
}

/**
 * Agent transition payload, emitted on agent_transition events when the
 * chatbot is running in supervisor mode. Lets clients render the multi-
 * agent routing flow as observable UI.
 */
export interface AIAgentTransition {
  from?: string;
  to?: string;
  /** Specialist agents the supervisor routed this turn to (e.g., ["sql"]). */
  route?: string[];
  /** Supervisor's stated reason for the routing decision, when available. */
  reason?: string;
  /** Echo of the client's page_context, when set. */
  page_context?: string;
}

/**
 * Supervisor routing plan, emitted as the payload of an agent_thought
 * event with kind="plan". Mirrors the server-side SupervisorPlan struct.
 */
export interface AISupervisorPlan {
  user_language?: string;
  route?: string[];
  sub_questions?: string[];
  requires_synthesis?: boolean;
  is_investigative?: boolean;
  min_tool_calls?: number;
}

/**
 * Agent thought payload, emitted on agent_thought events. Each event is
 * one discrete piece of agent reasoning. Render as a "thought process"
 * stream alongside the final response.
 *
 * Kind is one of:
 *   - "plan":        the supervisor's routing decision (plan populated)
 *   - "reasoning":   streamed reasoning text from a specialist (delta)
 *   - "tool_call":   the agent decided to call a tool (tool_name + tool_args)
 *   - "tool_result": short summary of a tool's result (delta)
 */
export interface AIAgentThought {
  /** Agent that produced this thought: supervisor|sql|kb|action|chat|synthesizer|verifier. */
  agent: string;
  kind: "plan" | "reasoning" | "tool_call" | "tool_result";
  /** Streamed reasoning or short tool_result summary. */
  delta?: string;
  /** Tool name for kind=tool_call. */
  tool_name?: string;
  /** Tool arguments for kind=tool_call (raw JSON). */
  tool_args?: unknown;
  /** Supervisor plan for kind=plan. */
  plan?: AISupervisorPlan;
}

/**
 * AI chat server message
 */
export interface AIChatServerMessage {
  type:
    | "chat_started"
    | "progress"
    | "content"
    | "content_reset"
    | "query_result"
    | "tool_result"
    | "agent_transition"
    | "agent_thought"
    | "confirmation_required"
    | "done"
    | "error"
    | "cancelled";
  conversation_id?: string;
  message_id?: string;
  chatbot?: string;
  step?: string;
  message?: string;
  delta?: string;
  query?: string;
  summary?: string;
  row_count?: number;
  data?: Record<string, unknown>[];
  usage?: AIUsageStats;
  /** Intent rules that fired for this turn (Ask 5). Empty when none match. */
  matched_intent_rules?: AIMatchedIntentRule[];
  /** Per-user daily quota snapshot at turn end (Ask 2). Omitted when no limits configured. */
  daily_quota?: AIDailyQuotaSnapshot;
  /** Agent transition payload, present on agent_transition events (supervisor mode). */
  agent_transition?: AIAgentTransition;
  /** Agent thought payload, present on agent_thought events (supervisor mode). */
  agent_thought?: AIAgentThought;
  /** Currently-active specialist agent name, on agent_transition events. */
  agent?: string;
  /** Echo of the client's page_context, on agent_transition events. */
  page_context?: string;
  error?: string;
  code?: string;
  /** Underlying cause of an error. The server sends it to instance admins only. */
  detail?: string;
  /** True on done events whose answer stopped at the model's token limit. */
  truncated?: boolean;
  /** Verifier verdict, on done events of investigative turns. */
  verify?: AIVerifySummary;
  /** A tool call awaiting the user's answer, on confirmation_required events. */
  confirmation?: AIConfirmationRequest;
}

/**
 * The verifier's verdict on an investigative turn's answer, carried on the
 * done event. Repaired is true when a failed verdict led to a repair pass
 * whose answer replaced the original.
 */
export interface AIVerifySummary {
  language_ok: boolean;
  grounding_ok: boolean;
  issues?: string[];
  repaired?: boolean;
}

/**
 * A tool call the action agent wants to run and will run only once the
 * client answers it with a confirm message. Sent only for chatbots that
 * opted in with @fluxbase:confirm-actions.
 */
export interface AIConfirmationRequest {
  confirmation_id: string;
  agent: string;
  tool_name: string;
  tool_args?: Record<string, unknown>;
  /** One line from the model on what the call will do. */
  reason?: string;
}
export interface AIUsageStats {
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens?: number;
  /**
   * Subset of prompt_tokens served from the provider's prompt cache
   * (OpenAI automatic prefix caching, Anthropic prompt caching). 0 when
   * caching didn't fire or the provider doesn't report it. (Ask 4)
   */
  cached_tokens?: number;
}

/**
 * One intent rule that fired for a user message (Ask 5). Mirrors the
 * chatbot's @fluxbase:intent-rules entry plus the specific keyword that matched.
 */
export interface AIMatchedIntentRule {
  keyword: string;
  required_table?: string;
  forbidden_table?: string;
  required_tool?: string;
  forbidden_tool?: string;
}

/**
 * Per-user daily quota snapshot returned in the done event (Ask 2) and by
 * fluxbase.ai.getUsage(). Counts are best-effort in-memory; they reset on
 * server restart and are per-instance in multi-replica deployments.
 */
export interface AIDailyQuotaSnapshot {
  requests: AIQuota;
  tokens: AIQuota;
  /** RFC3339 timestamp of when the counters roll over to zero. */
  resets_at?: string;
}

/** One half of AIDailyQuotaSnapshot. */
export interface AIQuota {
  used: number;
  /** Configured limit; 0 means unlimited. */
  limit: number;
}

/**
 * AI conversation summary
 */
export interface AIConversation {
  id: string;
  chatbot_id: string;
  user_id?: string;
  session_id?: string;
  title?: string;
  status: "active" | "archived";
  turn_count: number;
  total_prompt_tokens: number;
  total_completion_tokens: number;
  created_at: string;
  updated_at: string;
  last_message_at: string;
  expires_at?: string;
}

/**
 * AI conversation message
 */
export interface AIConversationMessage {
  id: string;
  conversation_id: string;
  role: AIChatMessageRole;
  content: string;
  tool_call_id?: string;
  tool_name?: string;
  executed_sql?: string;
  sql_result_summary?: string;
  sql_row_count?: number;
  sql_error?: string;
  sql_duration_ms?: number;
  prompt_tokens?: number;
  completion_tokens?: number;
  created_at: string;
  sequence_number: number;
}

// ============================================================================
// AI User Conversation History Types
// ============================================================================

/**
 * User's conversation summary (list view)
 */
export interface AIUserConversationSummary {
  id: string;
  chatbot: string;
  namespace: string;
  title?: string;
  preview: string;
  message_count: number;
  created_at: string;
  updated_at: string;
}

/**
 * Query result data in a user message
 */
export interface AIUserQueryResult {
  query?: string;
  summary: string;
  row_count: number;
  data?: Record<string, unknown>[];
}

/**
 * Token usage stats in a user message
 */
export interface AIUserUsageStats {
  prompt_tokens: number;
  completion_tokens: number;
  total_tokens?: number;
}

/**
 * User's message in conversation detail view
 */
export interface AIUserMessage {
  id: string;
  role: "user" | "assistant";
  content: string;
  timestamp: string;
  query_results?: AIUserQueryResult[]; // Array of query results for assistant messages
  usage?: AIUserUsageStats;
}

/**
 * User's conversation detail with messages
 */
export interface AIUserConversationDetail {
  id: string;
  chatbot: string;
  namespace: string;
  title?: string;
  created_at: string;
  updated_at: string;
  messages: AIUserMessage[];
}

/**
 * Options for listing user conversations
 */
export interface ListConversationsOptions {
  /** Filter by chatbot name */
  chatbot?: string;
  /** Filter by namespace */
  namespace?: string;
  /** Number of conversations to return (default: 50, max: 100) */
  limit?: number;
  /** Offset for pagination */
  offset?: number;
}

/**
 * Result of listing user conversations
 */
export interface ListConversationsResult {
  conversations: AIUserConversationSummary[];
  total: number;
  has_more: boolean;
}

/**
 * Options for updating a conversation
 */
export interface UpdateConversationOptions {
  /** New title for the conversation */
  title: string;
}

// ============================================================================
// Knowledge Base Types (RAG)
// ============================================================================

/**
 * Knowledge base summary
 */
export interface KnowledgeBaseSummary {
  id: string;
  name: string;
  namespace: string;
  description: string;
  enabled: boolean;
  document_count: number;
  total_chunks: number;
  embedding_model: string;
  created_at: string;
  updated_at: string;
}

/**
 * Knowledge base full details
 */
export interface KnowledgeBase extends KnowledgeBaseSummary {
  embedding_dimensions: number;
  chunk_size: number;
  chunk_overlap: number;
  chunk_strategy: string;
  source: string;
  created_by?: string;
  entity_extraction_enabled?: boolean;
  entity_extraction_strategy?: string;
  rerank_enabled?: boolean;
}

/**
 * Request to create a knowledge base
 */
export interface CreateKnowledgeBaseRequest {
  name: string;
  namespace?: string;
  description?: string;
  visibility?: "private" | "shared" | "public";
  embedding_model?: string;
  embedding_dimensions?: number;
  chunk_size?: number;
  chunk_overlap?: number;
  chunk_strategy?: string;
  /** Toggle entity extraction for this KB (default true) */
  entity_extraction_enabled?: boolean;
  /** Entity extraction strategy: "rules", "llm", or "hybrid" (default inherits ai.entity_extraction_strategy) */
  entity_extraction_strategy?: "rules" | "llm" | "hybrid" | "";
  /** Opt this KB's results into reranking when a reranker is configured (default true) */
  rerank_enabled?: boolean;
  /** Permissions granted to users on creation */
  initial_permissions?: Array<{
    user_id: string;
    permission: "viewer" | "editor" | "owner";
  }>;
}

/**
 * Request to update a knowledge base
 */
export interface UpdateKnowledgeBaseRequest {
  name?: string;
  description?: string;
  visibility?: "private" | "shared" | "public";
  embedding_model?: string;
  embedding_dimensions?: number;
  chunk_size?: number;
  chunk_overlap?: number;
  chunk_strategy?: string;
  enabled?: boolean;
  entity_extraction_enabled?: boolean;
  entity_extraction_strategy?: "rules" | "llm" | "hybrid" | "";
  rerank_enabled?: boolean;
}

/**
 * Document status
 */
export type DocumentStatus = "pending" | "processing" | "indexed" | "failed";

/**
 * Document in a knowledge base
 */
export interface KnowledgeBaseDocument {
  id: string;
  knowledge_base_id: string;
  title: string;
  source_url?: string;
  source_type?: string;
  mime_type: string;
  content_hash: string;
  chunk_count: number;
  status: DocumentStatus;
  error_message?: string;
  metadata?: Record<string, string>;
  tags?: string[];
  created_at: string;
  updated_at: string;
}

/**
 * Request to add a document
 */
export interface AddDocumentRequest {
  title?: string;
  content: string;
  source?: string;
  mime_type?: string;
  metadata?: Record<string, string>;
}

/**
 * Response after adding a document
 */
export interface AddDocumentResponse {
  document_id: string;
  status: string;
  message: string;
}

/**
 * Response after uploading a document file
 */
export interface UploadDocumentResponse {
  document_id: string;
  status: string;
  message: string;
  filename: string;
  extracted_length: number;
  mime_type: string;
}

/**
 * Chatbot-knowledge base link
 */
export interface ChatbotKnowledgeBaseLink {
  id: string;
  chatbot_id: string;
  knowledge_base_id: string;
  /** Access level: full, filtered (per-user scoping), or tiered */
  access_level: string;
  enabled: boolean;
  max_chunks: number;
  similarity_threshold: number;
  priority: number;
  created_at: string;
}

/**
 * Request to link a knowledge base to a chatbot
 */
export interface LinkKnowledgeBaseRequest {
  knowledge_base_id: string;
  /**
   * Access level: "full" exposes all chunks to the chatbot, "filtered"
   * scopes retrieval to the calling user (default when omitted), "tiered"
   * uses priority-based routing.
   */
  access_level?: "full" | "filtered" | "tiered";
  priority?: number;
  max_chunks?: number;
  similarity_threshold?: number;
}

/**
 * Request to update a chatbot-knowledge base link
 */
export interface UpdateChatbotKnowledgeBaseRequest {
  /** Omitted leaves the current access level unchanged */
  access_level?: "full" | "filtered" | "tiered";
  priority?: number;
  max_chunks?: number;
  similarity_threshold?: number;
  enabled?: boolean;
}

/**
 * Search result from knowledge base
 */
export interface KnowledgeBaseSearchResult {
  chunk_id: string;
  document_id: string;
  document_title: string;
  knowledge_base_name?: string;
  content: string;
  similarity: number;
  metadata?: Record<string, unknown>;
}

/**
 * Request to search a knowledge base
 */
export interface SearchKnowledgeBaseRequest {
  query: string;
  /** Maximum number of chunks to return (default 10) */
  limit?: number;
  /** Search mode: "semantic", "keyword", or "hybrid" (default depends on endpoint) */
  mode?: "semantic" | "keyword" | "hybrid";
  /** Hybrid mode weighting for the semantic ranked list, 0-1 (keyword weight = 1 - semantic) */
  semantic_weight?: number;
  /** Minimum semantic similarity floor (cosine); 0 disables filtering */
  threshold?: number;
  /** Re-order results with the configured reranker (overrides the KB's rerank_enabled) */
  rerank?: boolean;
}

/**
 * Response from knowledge base search
 */
export interface SearchKnowledgeBaseResponse {
  results: KnowledgeBaseSearchResult[];
  count: number;
  query: string;
}

/**
 * Entity type classification (matching backend EntityType)
 */
export type EntityType =
  | "person"
  | "organization"
  | "location"
  | "concept"
  | "product"
  | "event"
  | "table"
  | "url"
  | "api_endpoint"
  | "datetime"
  | "code_reference"
  | "error"
  | "other";

/**
 * Extracted entity from knowledge base documents
 */
export interface Entity {
  id: string;
  knowledge_base_id: string;
  entity_type: EntityType;
  name: string;
  canonical_name: string;
  aliases: string[];
  metadata: Record<string, unknown>;
  document_count?: number;
  created_at: string;
  updated_at: string;
}

/**
 * Relationship between two entities
 */
export interface EntityRelationship {
  id: string;
  knowledge_base_id: string;
  source_entity_id: string;
  target_entity_id: string;
  relationship_type: string;
  confidence?: number;
  metadata: Record<string, unknown>;
  created_at: string;
  source_entity?: Entity;
  target_entity?: Entity;
}

/**
 * Knowledge graph data with entities and relationships
 */
export interface KnowledgeGraphData {
  entities: Entity[];
  relationships: EntityRelationship[];
  entity_count: number;
  relationship_count: number;
}

/**
 * Request to update a document
 */
export interface UpdateDocumentRequest {
  title?: string;
  tags?: string[];
  metadata?: Record<string, string>;
}

/**
 * Request to delete documents by filter
 */
export interface DeleteDocumentsByFilterRequest {
  tags?: string[];
  metadata?: Record<string, string>;
  metadata_filter?: Record<string, string>;
}

/**
 * Response from deleting documents by filter
 */
export interface DeleteDocumentsByFilterResponse {
  deleted_count: number;
}

// ============================================================================
// Table Export Types
// ============================================================================

/**
 * Column information for a table
 */
export interface TableColumn {
  name: string;
  data_type: string;
  is_nullable: boolean;
  default_value?: string;
  is_primary_key: boolean;
  is_foreign_key: boolean;
  is_unique: boolean;
  max_length?: number;
  position: number;
  /** Column description from PostgreSQL comment */
  description?: string;
  /** JSONB schema if this is a JSONB/JSON column with schema annotation */
  jsonb_schema?: JSONBSchema;
}

/**
 * Foreign key information for a table
 */
export interface TableForeignKey {
  name: string;
  column_name: string;
  referenced_schema: string;
  referenced_table: string;
  referenced_column: string;
  on_delete: string;
  on_update: string;
}

/**
 * Index information for a table
 */
export interface TableIndex {
  name: string;
  columns: string[];
  is_unique: boolean;
  is_primary: boolean;
}

/**
 * Detailed table information including columns
 */
export interface TableDetails {
  schema: string;
  name: string;
  type: string;
  columns: TableColumn[];
  primary_key: string[];
  foreign_keys: TableForeignKey[];
  indexes: TableIndex[];
  rls_enabled: boolean;
}

// ============================================================================
// Health Check Types
// ============================================================================

/**
 * Individual service health status (for detailed monitoring endpoint)
 */
export interface ServiceHealth {
  status: string; // "healthy", "degraded", "unhealthy"
  message?: string;
  latency_ms?: number;
}

/**
 * System health status response from public /health endpoint
 * Services are represented as booleans indicating availability
 */
export interface HealthResponse {
  status: string; // "ok" or "degraded"
  services: {
    database: boolean;
    realtime: boolean;
    database_size?: string; // e.g. "45 MB"
  };
  timestamp?: string;
}

// ============================================================================
// Admin Storage Types
// ============================================================================

/**
 * Storage bucket information (admin API)
 */
export interface AdminBucket {
  id: string;
  name: string;
  public: boolean;
  allowed_mime_types: string[] | null;
  max_file_size: number | null;
  created_at: string;
  updated_at: string;
}

/**
 * Response from listing buckets (admin API)
 */
export interface AdminListBucketsResponse {
  buckets: AdminBucket[];
}

/**
 * Storage object information (admin API)
 */
export interface AdminStorageObject {
  id: string;
  bucket: string;
  path: string;
  mime_type: string;
  size: number;
  metadata: Record<string, unknown> | null;
  owner_id: string | null;
  created_at: string;
  updated_at: string;
}

/**
 * Response from listing objects (admin API)
 */
export interface AdminListObjectsResponse {
  bucket: string;
  objects: AdminStorageObject[] | null;
  prefixes: string[];
  truncated: boolean;
}

// ============================================================================
// Fluxbase Response Types (Supabase-compatible)
// ============================================================================

/**
 * Base Fluxbase response type (Supabase-compatible)
 * Returns either `{ data, error: null }` on success or `{ data: null, error }` on failure
 *
 * The failure branch carries a {@link FluxbaseError}: the error instance the
 * SDK's fetch layer actually produces, hydrated with `status`, `code` and
 * `details` from the server envelope.
 */
export type FluxbaseResponse<T> =
  { data: T; error: null } | { data: null; error: FluxbaseError };

/**
 * Response type for operations that don't return data (void operations)
 */
export type VoidResponse = { error: FluxbaseError | null };

/**
 * Weak password information (Supabase-compatible)
 */
export interface WeakPassword {
  reasons: string[];
}

/**
 * Auth response with user and session (Supabase-compatible)
 */
export type AuthResponseData = {
  user: User;
  session: AuthSession | null;
  weakPassword?: WeakPassword;
};

/**
 * Fluxbase auth response
 */
export type FluxbaseAuthResponse = FluxbaseResponse<AuthResponseData>;

/**
 * User response
 */
export type UserResponse = FluxbaseResponse<{ user: User }>;

/**
 * Session response
 */
export type SessionResponse = FluxbaseResponse<{ session: AuthSession }>;

/**
 * Generic data response
 */
export type DataResponse<T> = FluxbaseResponse<T>;

// ============================================================================
// PostGIS / GeoJSON Types
// ============================================================================

/**
 * GeoJSON Position type (longitude, latitude, optional altitude)
 */
export type GeoJSONPosition = [number, number] | [number, number, number];

/**
 * GeoJSON Point geometry
 */
export interface GeoJSONPoint {
  type: "Point";
  coordinates: GeoJSONPosition;
}

/**
 * GeoJSON LineString geometry
 */
export interface GeoJSONLineString {
  type: "LineString";
  coordinates: GeoJSONPosition[];
}

/**
 * GeoJSON Polygon geometry
 */
export interface GeoJSONPolygon {
  type: "Polygon";
  coordinates: GeoJSONPosition[][];
}

/**
 * GeoJSON MultiPoint geometry
 */
export interface GeoJSONMultiPoint {
  type: "MultiPoint";
  coordinates: GeoJSONPosition[];
}

/**
 * GeoJSON MultiLineString geometry
 */
export interface GeoJSONMultiLineString {
  type: "MultiLineString";
  coordinates: GeoJSONPosition[][];
}

/**
 * GeoJSON MultiPolygon geometry
 */
export interface GeoJSONMultiPolygon {
  type: "MultiPolygon";
  coordinates: GeoJSONPosition[][][];
}

/**
 * GeoJSON GeometryCollection
 */
export interface GeoJSONGeometryCollection {
  type: "GeometryCollection";
  geometries: GeoJSONGeometry[];
}

/**
 * Union of all GeoJSON geometry types
 */
export type GeoJSONGeometry =
  | GeoJSONPoint
  | GeoJSONLineString
  | GeoJSONPolygon
  | GeoJSONMultiPoint
  | GeoJSONMultiLineString
  | GeoJSONMultiPolygon
  | GeoJSONGeometryCollection;

/**
 * GeoJSON Feature with optional properties
 */
export interface GeoJSONFeature<P = Record<string, unknown>> {
  type: "Feature";
  geometry: GeoJSONGeometry;
  properties: P | null;
  id?: string | number;
}

/**
 * GeoJSON FeatureCollection
 */
export interface GeoJSONFeatureCollection<P = Record<string, unknown>> {
  type: "FeatureCollection";
  features: Array<GeoJSONFeature<P>>;
}

// ============================================================================
// RPC (Remote Procedure Call) Types
// ============================================================================

/**
 * RPC procedure summary for listings
 */
export interface RPCProcedureSummary {
  id: string;
  name: string;
  namespace: string;
  description?: string;
  allowed_tables: string[];
  allowed_schemas: string[];
  max_execution_time_seconds: number;
  require_role?: string;
  is_public: boolean;
  enabled: boolean;
  version: number;
  source: string;
  created_at: string;
  updated_at: string;
}

/**
 * Full RPC procedure details
 */
export interface RPCProcedure extends RPCProcedureSummary {
  sql_query: string;
  original_code?: string;
  input_schema?: Record<string, string>;
  output_schema?: Record<string, string>;
  created_by?: string;
}

/**
 * RPC execution status
 */
export type RPCExecutionStatus =
  "pending" | "running" | "completed" | "failed" | "cancelled" | "timeout";

/**
 * RPC execution record
 */
export interface RPCExecution {
  id: string;
  procedure_id?: string;
  procedure_name: string;
  namespace: string;
  status: RPCExecutionStatus;
  input_params?: Record<string, unknown>;
  result?: unknown;
  error_message?: string;
  rows_returned?: number;
  duration_ms?: number;
  user_id?: string;
  user_role?: string;
  user_email?: string;
  is_async: boolean;
  created_at: string;
  started_at?: string;
  completed_at?: string;
}

/**
 * RPC invocation response
 */
export interface RPCInvokeResponse<T = unknown> {
  execution_id: string;
  status: RPCExecutionStatus;
  result?: T;
  rows_returned?: number;
  duration_ms?: number;
  error?: string;
}

/**
 * Execution log entry (shared by jobs, RPC, and functions)
 */
export interface ExecutionLog {
  /** Unique log entry ID */
  id: number;
  /** ID of the execution (job ID, RPC execution ID, or function execution ID) */
  execution_id: string;
  /** Line number within the execution log */
  line_number: number;
  /** Log level (debug, info, warn, error) */
  level: string;
  /** Log message content */
  message: string;
  /** Timestamp of the log entry */
  timestamp: string;
  /** Additional structured fields */
  fields?: Record<string, unknown>;
}

/**
 * RPC execution log entry
 * @deprecated Use ExecutionLog instead
 */
export type RPCExecutionLog = ExecutionLog;

/**
 * RPC procedure specification for sync operations
 */
export interface RPCProcedureSpec {
  name: string;
  code: string;
  description?: string;
  enabled?: boolean;
}

/**
 * Options for syncing RPC procedures
 */
export interface SyncRPCOptions {
  namespace?: string;
  procedures?: RPCProcedureSpec[];
  options?: {
    delete_missing?: boolean;
    dry_run?: boolean;
  };
}

/**
 * Result of RPC sync operation
 */
export interface SyncRPCResult {
  message: string;
  namespace: string;
  summary: {
    created: number;
    updated: number;
    deleted: number;
    unchanged: number;
    errors: number;
  };
  details: {
    created: string[];
    updated: string[];
    deleted: string[];
    unchanged: string[];
  };
  errors: Array<{
    procedure: string;
    error: string;
  }>;
  dry_run: boolean;
}

/**
 * Options for updating an RPC procedure
 */
export interface UpdateRPCProcedureRequest {
  description?: string;
  enabled?: boolean;
  is_public?: boolean;
  require_role?: string;
  max_execution_time_seconds?: number;
  allowed_tables?: string[];
  allowed_schemas?: string[];
}

/**
 * Filters for listing RPC executions
 */
export interface RPCExecutionFilters {
  namespace?: string;
  procedure?: string;
  status?: RPCExecutionStatus;
  user_id?: string;
  limit?: number;
  offset?: number;
}

// ============================================================================
// Vector Search Types (pgvector)
// ============================================================================

/**
 * Vector distance metric for similarity search
 * - l2: Euclidean distance (L2 norm) - lower is more similar
 * - cosine: Cosine distance - lower is more similar (1 - cosine similarity)
 * - inner_product: Negative inner product - lower is more similar
 */
export type VectorMetric = "l2" | "cosine" | "inner_product";

/**
 * Options for vector similarity ordering
 */
export interface VectorOrderOptions {
  /** The vector to compare against */
  vector: number[];
  /** Distance metric to use */
  metric?: VectorMetric;
}

/**
 * Request for vector embedding generation
 */
export interface EmbedRequest {
  /** Text to embed (single) */
  text?: string;
  /** Multiple texts to embed */
  texts?: string[];
  /** Embedding model to use (defaults to configured model) */
  model?: string;
  /** Provider ID to use for embedding (admin-only, defaults to configured embedding provider) */
  provider?: string;
}

/**
 * Response from vector embedding generation
 */
export interface EmbedResponse {
  /** Generated embeddings (one per input text) */
  embeddings: number[][];
  /** Model used for embedding */
  model: string;
  /** Dimensions of the embeddings */
  dimensions: number;
  /** Token usage information */
  usage?: {
    prompt_tokens: number;
    total_tokens: number;
  };
}

/**
 * Options for vector search via the convenience endpoint
 */
export interface VectorSearchOptions {
  /** Table to search in */
  table: string;
  /** Vector column to search */
  column: string;
  /** Text query to search for (will be auto-embedded) */
  query?: string;
  /** Direct vector input (alternative to text query) */
  vector?: number[];
  /** Distance metric to use */
  metric?: VectorMetric;
  /** Minimum similarity threshold (0-1 for cosine, varies for others) */
  match_threshold?: number;
  /** Maximum number of results */
  match_count?: number;
  /** Columns to select (default: all) */
  select?: string;
  /** Additional filters to apply */
  filters?: QueryFilter[];
}

/**
 * Result from vector search
 */
export interface VectorSearchResult<T = Record<string, unknown>> {
  /** Matched records */
  data: T[];
  /** Distance scores for each result */
  distances: number[];
  /** Embedding model used (if query text was embedded) */
  model?: string;
}

// ============================================================================
// Execution Log Streaming Types
// ============================================================================

/**
 * Log level for execution logs
 */
export type ExecutionLogLevel = "debug" | "info" | "warn" | "error";

/**
 * Execution type for log subscriptions
 */
export type ExecutionType = "function" | "job" | "rpc";

/**
 * Execution log event received from realtime subscription
 */
export interface ExecutionLogEvent {
  /** Unique execution ID */
  execution_id: string;
  /** Type of execution */
  execution_type: ExecutionType;
  /** Line number in the execution log */
  line_number: number;
  /** Log level */
  level: ExecutionLogLevel;
  /** Log message content */
  message: string;
  /** Timestamp of the log entry */
  timestamp: string;
  /** Additional fields */
  fields?: Record<string, unknown>;
}

/**
 * Callback for execution log events
 */
export type ExecutionLogCallback = (log: ExecutionLogEvent) => void;

/**
 * Configuration for execution log subscription
 */
export interface ExecutionLogConfig {
  /** Execution ID to subscribe to */
  execution_id: string;
  /** Type of execution (function, job, rpc) */
  type?: ExecutionType;
}

// ============================================================================
// Database Branching Types
// ============================================================================

/**
 * Branch status
 */
export type BranchStatus =
  "creating" | "ready" | "migrating" | "error" | "deleting" | "deleted";

/**
 * Branch type
 */
export type BranchType = "main" | "preview" | "persistent";

/**
 * Data clone mode when creating a branch
 */
export type DataCloneMode = "schema_only" | "full_clone" | "seed_data";

/**
 * Database branch information
 */
export interface Branch {
  /** Unique branch identifier */
  id: string;
  /** Display name of the branch */
  name: string;
  /** URL-safe slug for the branch */
  slug: string;
  /** Actual database name */
  database_name: string;
  /** Current status of the branch */
  status: BranchStatus;
  /** Type of branch */
  type: BranchType;
  /** Parent branch ID (for feature branches) */
  parent_branch_id?: string;
  /** How data was cloned when branch was created */
  data_clone_mode: DataCloneMode;
  /** GitHub PR number if this is a preview branch */
  github_pr_number?: number;
  /** GitHub PR URL */
  github_pr_url?: string;
  /** GitHub repository (owner/repo) */
  github_repo?: string;
  /** Error message if status is 'error' */
  error_message?: string;
  /** User ID who created the branch */
  created_by?: string;
  /** When the branch was created */
  created_at: string;
  /** When the branch was last updated */
  updated_at: string;
  /** When the branch will automatically expire */
  expires_at?: string;
}

/**
 * Options for creating a new branch
 */
export interface CreateBranchOptions {
  /** Parent branch to clone from (defaults to main) */
  parentBranchId?: string;
  /** How to clone data */
  dataCloneMode?: DataCloneMode;
  /** Branch type */
  type?: BranchType;
  /** GitHub PR number (for preview branches) */
  githubPRNumber?: number;
  /** GitHub PR URL */
  githubPRUrl?: string;
  /** GitHub repository (owner/repo) */
  githubRepo?: string;
  /** Duration until branch expires (e.g., "24h", "7d") */
  expiresIn?: string;
}

/**
 * Options for listing branches
 */
export interface ListBranchesOptions {
  /** Filter by branch status */
  status?: BranchStatus;
  /** Filter by branch type */
  type?: BranchType;
  /** Filter by GitHub repository */
  githubRepo?: string;
  /** Only show branches created by the current user */
  mine?: boolean;
  /** Maximum number of branches to return */
  limit?: number;
  /** Offset for pagination */
  offset?: number;
}

/**
 * Response from listing branches
 */
export interface ListBranchesResponse {
  branches: Branch[];
  total: number;
  limit: number;
  offset: number;
}

/**
 * Branch activity log entry
 */
export interface BranchActivity {
  /** Activity ID */
  id: string;
  /** Branch ID */
  branch_id: string;
  /** Action performed */
  action: string;
  /** Activity status */
  status: "success" | "failed" | "pending";
  /** Additional details */
  details?: Record<string, unknown>;
  /** User who performed the action */
  executed_by?: string;
  /** When the activity occurred */
  created_at: string;
}

/**
 * Connection pool statistics
 */
export interface BranchPoolStats {
  /** Branch slug */
  slug: string;
  /** Number of active connections */
  active_connections: number;
  /** Number of idle connections */
  idle_connections: number;
  /** Total connections created */
  total_connections: number;
  /** When the pool was created */
  created_at: string;
}

// ============================================================================
// Realtime Admin Types
// ============================================================================

/**
 * Request to enable realtime on a table
 */
export interface EnableRealtimeRequest {
  /** Schema name (default: 'public') */
  schema: string;
  /** Table name */
  table: string;
  /** Events to track (default: ['INSERT', 'UPDATE', 'DELETE']) */
  events?: ("INSERT" | "UPDATE" | "DELETE")[];
  /** Columns to exclude from notifications */
  exclude?: string[];
}

/**
 * Response after enabling realtime on a table
 */
export interface EnableRealtimeResponse {
  /** Schema name */
  schema: string;
  /** Table name */
  table: string;
  /** Events being tracked */
  events: string[];
  /** Name of the created trigger */
  trigger_name: string;
  /** Columns excluded from notifications */
  exclude?: string[];
}

/**
 * Status of realtime for a table
 */
export interface RealtimeTableStatus {
  /** Registry ID */
  id?: number;
  /** Schema name */
  schema: string;
  /** Table name */
  table: string;
  /** Whether realtime is enabled */
  realtime_enabled: boolean;
  /** Events being tracked */
  events: string[];
  /** Columns excluded from notifications */
  excluded_columns?: string[];
  /** When realtime was enabled */
  created_at?: string;
  /** When configuration was last updated */
  updated_at?: string;
}

/**
 * Response listing realtime-enabled tables
 */
export interface ListRealtimeTablesResponse {
  /** List of tables with realtime enabled */
  tables: RealtimeTableStatus[];
  /** Total count */
  count: number;
}

/**
 * Request to update realtime configuration
 */
export interface UpdateRealtimeConfigRequest {
  /** Events to track */
  events?: ("INSERT" | "UPDATE" | "DELETE")[];
  /** Columns to exclude from notifications */
  exclude?: string[];
}

// ============================================================================
// Multi-Tenancy Types
// ============================================================================

/**
 * Tenant status
 */
export type TenantStatus = "creating" | "active" | "deleting" | "error";

/**
 * Tenant in the system
 */
export interface Tenant {
  /** Unique identifier for the tenant */
  id: string;
  /** URL-friendly identifier (e.g., "acme-corp") */
  slug: string;
  /** Display name */
  name: string;
  /** Database name (null = uses main database, for backward compatibility) */
  db_name?: string | null;
  /** Current status of the tenant */
  status: TenantStatus;
  /** Whether this is the default tenant */
  is_default: boolean;
  /** Arbitrary metadata */
  metadata?: Record<string, unknown>;
  /** Creation timestamp */
  created_at: string;
  /** Last update timestamp */
  updated_at?: string;
  /** Soft delete timestamp */
  deleted_at?: string | null;
}

/**
 * Tenant admin assignment
 * With database-per-tenant, admins are assigned to tenants (no roles needed)
 */
export interface TenantAdminAssignment {
  /** Unique identifier for the assignment */
  id: string;
  /** Tenant ID */
  tenant_id: string;
  /** User ID */
  user_id: string;
  /** Creation timestamp */
  created_at: string;
}

/**
 * Admin with user details (returned by listAdmins)
 */
export interface TenantAdminWithUser extends TenantAdminAssignment {
  /** User's email */
  email: string;
  /** User's dashboard role */
  dashboard_role: string;
}

/**
 * Tenant with user's role (for "my tenants" endpoint)
 */
export interface TenantWithRole extends Tenant {
  /** Current user's role in this tenant (always tenant_admin with database-per-tenant) */
  my_role: "tenant_admin";
}

/**
 * Options for creating a tenant
 */
export interface CreateTenantOptions {
  /** URL-friendly identifier (lowercase letters, numbers, hyphens) */
  slug: string;
  /** Display name */
  name: string;
  /** Optional metadata */
  metadata?: Record<string, unknown>;
}

/**
 * Options for updating a tenant
 */
export interface UpdateTenantOptions {
  /** New display name */
  name?: string;
  /** Updated metadata */
  metadata?: Record<string, unknown>;
}

/**
 * Options for assigning an admin to a tenant
 */
export interface AssignAdminOptions {
  /** User ID to assign as admin */
  user_id: string;
}

// ============================================================================
// Service Key Types
// ============================================================================

/**
 * Service key for API authentication
 * Each tenant has their own service_keys table in their database
 */
export interface ServiceKey {
  /** Unique identifier */
  id: string;
  /** Display name */
  name: string;
  /** Description */
  description?: string;
  /** Key prefix (first 16 chars, for identification) */
  key_prefix: string;
  /**
   * Key type.
   * - `anon` — anonymous access
   * - `publishable` — publishable client key (browser-safe)
   * - `service` — elevated privileges, bypasses RLS (legacy admin-API type)
   * - `tenant_service` — elevated, tenant-scoped (RLS-enforced)
   * - `global_service` — elevated, cross-tenant, bypasses RLS
   */
  key_type:
    "anon" | "publishable" | "service" | "tenant_service" | "global_service";
  /** Permission scopes */
  scopes: string[];
  /** Allowed table namespaces */
  allowed_namespaces?: string[];
  /** Whether the key is enabled */
  enabled: boolean;
  /** Rate limit per minute */
  rate_limit_per_minute?: number;
  /** Rate limit per hour */
  rate_limit_per_hour?: number;
  /** User who created the key */
  created_by?: string;
  /** Creation timestamp */
  created_at: string;
  /** Last usage timestamp */
  last_used_at?: string;
  /** Expiration timestamp */
  expires_at?: string;
  /** Revocation timestamp */
  revoked_at?: string;
  /** Deprecation timestamp (for key rotation) */
  deprecated_at?: string;
  /** Grace period end for deprecated keys */
  grace_period_ends_at?: string;
  /** ID of replacement key (after rotation) */
  replaced_by?: string;
}

/**
 * Service key with the full key value (only returned on creation)
 */
export interface ServiceKeyWithKey extends ServiceKey {
  /** The full key value - only shown once at creation */
  key: string;
}

/**
 * Options for creating a service key
 */
export interface CreateServiceKeyRequest {
  /** Display name */
  name: string;
  /** Description */
  description?: string;
  /** Key type: anon or service */
  key_type: "anon" | "service";
  /** Permission scopes (default: ['*'] for service, ['read'] for anon) */
  scopes?: string[];
  /** Allowed table namespaces */
  allowed_namespaces?: string[];
  /** Rate limit per minute */
  rate_limit_per_minute?: number;
  /** Rate limit per hour */
  rate_limit_per_hour?: number;
  /** Expiration timestamp */
  expires_at?: string;
}

/**
 * Options for updating a service key
 */
export interface UpdateServiceKeyRequest {
  /** New display name */
  name?: string;
  /** New description */
  description?: string;
  /** New permission scopes */
  scopes?: string[];
  /** New allowed namespaces */
  allowed_namespaces?: string[];
  /** Enable/disable the key */
  enabled?: boolean;
  /** New rate limit per minute */
  rate_limit_per_minute?: number;
  /** New rate limit per hour */
  rate_limit_per_hour?: number;
}

/**
 * Options for revoking a service key
 */
export interface RevokeServiceKeyRequest {
  /** Reason for revocation */
  reason?: string;
}

/**
 * Options for deprecating a service key
 */
export interface DeprecateServiceKeyRequest {
  /** Reason for deprecation */
  reason?: string;
  /** Grace period in hours before key is disabled */
  grace_period_hours?: number;
}

// ===========================================================================
// AI ADMIN: METRICS, CONVERSATIONS, AUDIT, TABLES, SYNC CONFIGS, DOC PERMS
// ===========================================================================

/** Aggregated AI metrics (GET /api/v1/admin/ai/metrics) */
export interface AIMetrics {
  total_requests: number;
  total_tokens: number;
  total_prompt_tokens: number;
  total_completion_tokens: number;
  active_conversations: number;
  total_conversations: number;
  chatbot_stats: Array<{
    chatbot_id: string;
    chatbot_name: string;
    requests: number;
    tokens: number;
    error_count: number;
  }>;
  provider_stats: Array<{
    provider_id: string;
    provider_name: string;
    requests: number;
    avg_latency_ms: number;
  }>;
  error_rate: number;
  avg_response_time_ms: number;
}

/** Admin view of an AI conversation (GET /api/v1/admin/ai/conversations) */
export interface AdminConversationSummary {
  id: string;
  chatbot_id: string;
  chatbot_name: string;
  user_id?: string;
  user_email?: string;
  session_id?: string;
  title?: string;
  status: string;
  turn_count: number;
  total_prompt_tokens: number;
  total_completion_tokens: number;
  created_at: string;
  updated_at: string;
  last_message_at?: string;
}

export interface AdminConversationListResponse {
  conversations: AdminConversationSummary[];
  total: number;
  total_count: number;
}

export interface AdminConversationQuery {
  chatbot_id?: string;
  user_id?: string;
  status?: string;
  limit?: number;
  offset?: number;
}

/** Message within an admin conversation view */
export interface AdminMessageDetail {
  id: string;
  conversation_id: string;
  role: string;
  content: string;
  tool_call_id?: string;
  tool_name?: string;
  created_at: string;
}

export interface AdminMessagesResponse {
  messages: AdminMessageDetail[];
  total: number;
}

/** SQL audit log entry (GET /api/v1/admin/ai/audit) */
export interface AuditLogEntry {
  id: string;
  chatbot_id?: string;
  chatbot_name?: string;
  conversation_id?: string;
  message_id?: string;
  user_id?: string;
  user_email?: string;
  generated_sql: string;
  sanitized_sql?: string;
  executed: boolean;
  validation_passed?: boolean;
  validation_errors?: string[];
  success: boolean;
  error_message?: string;
  execution_duration_ms?: number;
  created_at: string;
}

export interface AuditLogResponse {
  entries: AuditLogEntry[];
  total: number;
  total_count?: number;
}

export interface AuditLogQuery {
  chatbot_id?: string;
  user_id?: string;
  success?: boolean;
  limit?: number;
  offset?: number;
}

/** Table available for knowledge base export (GET /api/v1/admin/ai/tables) */
export interface ExportableTable {
  schema: string;
  table: string;
  columns?: Array<{
    name: string;
    data_type: string;
    nullable?: boolean;
  }>;
  row_estimate?: number;
}

export interface ExportableTablesResponse {
  tables: ExportableTable[];
}

/** Request to export a table into a knowledge base as a document */
export interface ExportTableToKBRequest {
  knowledge_base_id: string;
  columns?: string[];
  include_sample_rows?: boolean;
  sample_row_count?: number;
  include_foreign_keys?: boolean;
  include_indexes?: boolean;
  /** Overrides the column marking per-user data (default "user_id" convention) */
  user_id_column?: string;
}

export interface ExportTableToKBResponse {
  document_id: string;
  chunks_created?: number;
  message?: string;
}

/** Table-to-KB sync configuration (periodic/sync-on-change exports) */
export interface TableExportSyncConfig {
  id: string;
  knowledge_base_id: string;
  schema_name: string;
  table_name: string;
  columns?: string[];
  sync_mode: "manual" | "automatic";
  sync_on_insert: boolean;
  sync_on_update: boolean;
  sync_on_delete: boolean;
  debounce_seconds: number;
  include_foreign_keys: boolean;
  include_indexes: boolean;
  last_sync_at?: string;
  last_sync_status?: string;
  last_sync_error?: string;
  created_at: string;
  updated_at: string;
}

export interface CreateSyncConfigRequest {
  schema_name: string;
  table_name: string;
  columns?: string[];
  sync_mode?: "manual" | "automatic";
  sync_on_insert?: boolean;
  sync_on_update?: boolean;
  sync_on_delete?: boolean;
  debounce_seconds?: number;
  include_foreign_keys?: boolean;
  include_indexes?: boolean;
}

export interface UpdateSyncConfigRequest {
  columns?: string[];
  sync_mode?: "manual" | "automatic";
  sync_on_insert?: boolean;
  sync_on_update?: boolean;
  sync_on_delete?: boolean;
  debounce_seconds?: number;
  include_foreign_keys?: boolean;
  include_indexes?: boolean;
}

/** Per-document permission grant (admin) */
export interface DocumentPermissionGrant {
  id: string;
  document_id: string;
  user_id: string;
  permission: "viewer" | "editor" | "owner";
  granted_by: string;
  granted_at: string;
}

export interface GrantDocumentPermissionRequest {
  user_id: string;
  permission: "viewer" | "editor" | "owner";
}

/** Vector capabilities (GET /api/v1/capabilities/vector) */
export interface VectorCapabilities {
  enabled: boolean;
  pgvector_installed?: boolean;
  pgvector_version?: string;
  embedding_enabled?: boolean;
  embedding_provider?: string;
  embedding_model?: string;
}

// ===========================================================================
// USER KNOWLEDGE BASE: PERMISSIONS, DEBUG SEARCH, CHATBOT LINKS
// ===========================================================================

/** KB-level permission grant (share) */
export interface KBPermission {
  id: string;
  knowledge_base_id: string;
  user_id: string;
  permission: "viewer" | "editor" | "owner";
  granted_by?: string;
  granted_at: string;
}

/** Chatbot linked to a knowledge base (GET /ai/knowledge-bases/:id/chatbots) */
export interface ChatbotSummaryForKB {
  id: string;
  name: string;
  enabled?: boolean;
  access_level?: string;
  max_chunks?: number;
  similarity_threshold?: number;
}

/** Debug search response: results plus the effective search options */
export interface KBDebugSearchResponse {
  query: string;
  results: KnowledgeBaseSearchResult[];
  result_count: number;
  search_options?: Record<string, unknown>;
  knowledge_base?: { id: string; name: string };
  debug_info?: Record<string, unknown>;
}
