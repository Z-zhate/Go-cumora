#!/usr/bin/env node
// 幂等重建本地测试身份：local-test-user@personal
// 用法：node scripts/seed-local-test-user.mjs
import { randomBytes, createHash } from 'node:crypto'
import pg from 'pg'

const dsn = process.env.MIGRATE_DATABASE_URL || 'postgres://postgres:postgres@localhost:5432/cgpool?sslmode=disable'
const client = new pg.Client({ connectionString: dsn })
await client.connect()

const userId = 'local-test-user'
const companyId = 'personal'
const email = 'local-test@cgpool.local'
const displayName = 'Local Test User'
const token = randomBytes(32).toString('base64url')
const tokenHash = createHash('sha256').update(token).digest('base64url')

try {
  await client.query('BEGIN')
  await client.query(
    `INSERT INTO users (id, email, display_name, password_hash, email_verified_at, is_admin)
     VALUES ($1,$2,$3,NULL,NOW(),TRUE)
     ON CONFLICT (id) DO UPDATE SET email=EXCLUDED.email, display_name=EXCLUDED.display_name, deleted_at=NULL, suspended_at=NULL, is_admin=TRUE`,
    [userId, email, displayName]
  )
  await client.query(`UPDATE companies SET owner_user_id=$1 WHERE id=$2`, [userId, companyId])
  await client.query(
    `INSERT INTO company_members (company_id,user_id,role) VALUES ($1,$2,'owner') ON CONFLICT (company_id,user_id) DO UPDATE SET role='owner'`,
    [companyId, userId]
  )
  await client.query(
    `INSERT INTO participants (id,company_id,kind,name,role,initial,avatar_bg,status) VALUES ($1,$2,'human',$3,'owner',$4,'#FF8870','avail') ON CONFLICT (id,company_id) DO UPDATE SET name=EXCLUDED.name, role='owner', status='avail'`,
    [userId, companyId, displayName, 'L']
  )
  await client.query(`DELETE FROM sessions WHERE user_id=$1`, [userId])
  await client.query(
    `INSERT INTO sessions (token_hash,user_id,expires_at,last_used_at,ip,user_agent) VALUES ($1,$2,NOW()+interval '7 days',NOW(),'127.0.0.1','seed-local-test-user')`,
    [tokenHash, userId]
  )
  await client.query('COMMIT')
  const url = `http://localhost:5180/#token=${encodeURIComponent(token)}&companyId=${companyId}`
  console.log(JSON.stringify({ userId, email, displayName, companyId, token, url }, null, 2))
  console.log(`\n直接打开：\n${url}\n`)
  console.log(`或控制台：\nlocalStorage.setItem('cgpool.auth.token','${token}'); localStorage.setItem('cgpool.auth.company','${companyId}'); location.reload()`)
} catch (e) {
  await client.query('ROLLBACK')
  throw e
} finally {
  await client.end()
}
