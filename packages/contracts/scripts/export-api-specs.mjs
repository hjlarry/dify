import assert from 'node:assert/strict'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { isDeepStrictEqual, parseArgs } from 'node:util'
import { gunzipSync, gzipSync } from 'node:zlib'

// The 1.21.1 Web build still imports types from retired screens. Only its
// generator reads this supplement. Go serves the retained documents directly.
const root = resolve(import.meta.dirname, '..')
const specs = resolve(root, '../../go-api/internal/platform/httpserver/apidocs/specs')
const output = join(root, 'openapi')
const supplement = join(root, 'scripts/web-1.21.1.json.gz')
const inputs = {
  console: 'console_api',
  'fastopenapi-console': 'fastopenapi',
  inner: 'inner_api',
  openapi: 'openapi_v1',
  service: 'v1',
  web: 'api',
}

function difference(reference, current) {
  return Object.fromEntries(
    Object.entries(reference).filter(([name, value]) => !isDeepStrictEqual(value, current[name])),
  )
}

function merge(current, extra) {
  return Object.fromEntries(
    Object.entries({ ...current, ...extra }).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)),
  )
}

const { values } = parseArgs({ options: { 'refresh-from': { type: 'string' } } })
const reference = values['refresh-from']
const extra = reference ? {} : JSON.parse(gunzipSync(readFileSync(supplement)).toString('utf8'))
mkdirSync(output, { recursive: true })
for (const [name, file] of Object.entries(inputs)) {
  const document = JSON.parse(readFileSync(join(specs, `${file}.json`), 'utf8'))
  const filename = `${name}-openapi.json`
  const original = reference && JSON.parse(readFileSync(join(reference, filename), 'utf8'))
  if (original) {
    extra[name] = {
      paths: difference(original.paths, document.paths),
      schemas: difference(original.components.schemas, document.components.schemas),
    }
  }
  document.paths = merge(document.paths, extra[name].paths)
  document.components.schemas = merge(document.components.schemas, extra[name].schemas)
  if (original) assert.deepEqual(document, original, filename)
  if (name === 'console') {
    // Keep the 1.21.1 supplement reproducible. Both backends accept a
    // client with optional workspace feature flags.
    const overlay = JSON.parse(readFileSync(join(specs, '../workspace_engine.json'), 'utf8'))
    const { ConsoleFeatureResponse, ...schemas } = overlay.components.schemas
    // Append after the baseline to preserve the generated operation names.
    Object.assign(document.paths, overlay.paths)
    Object.assign(document.components.schemas, schemas)
    Object.assign(
      document.components.schemas.ConsoleFeatureResponse.properties,
      ConsoleFeatureResponse.properties,
    )
  }
  // The guest passport preflight keeps the 1.21.1 response schema, while
  // standalone Web App login and its status endpoint are retired.
  if (name === 'web') {
    const status = document.paths['/login/status'].get
    delete document.paths['/login/status']
    document.paths['/passport/status'] = {
      get: {
        ...status,
        operationId: 'web_app_passport_status',
        description: 'Check publication access and the current guest passport',
      },
    }
  }
  writeFileSync(join(output, filename), `${JSON.stringify(document, null, 2)}\n`)
}
if (reference) writeFileSync(supplement, gzipSync(JSON.stringify(extra), { level: 9 }))
