CREATE TABLE IF NOT EXISTS account_denied_users (
 account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 PRIMARY KEY (account_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_account_denied_users_user ON account_denied_users(user_id);
CREATE TABLE IF NOT EXISTS account_denied_api_keys (
 account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 api_key_id BIGINT NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
 PRIMARY KEY (account_id, api_key_id)
);
CREATE INDEX IF NOT EXISTS idx_account_denied_api_keys_key ON account_denied_api_keys(api_key_id);
