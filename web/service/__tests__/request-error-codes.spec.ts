// @vitest-environment node

import { readdirSync, readFileSync } from 'node:fs'
import path from 'node:path'
import * as consoleErrorMaps from '@dify/contracts/api/console/errors.gen'
import * as webErrorMaps from '@dify/contracts/api/web/errors.gen'
import { describe, expect, it } from 'vite-plus/test'
import requestErrors from '@/i18n/locales/en-US/request-errors.json'
import {
  catalogedRequestErrorCodes,
  defaultForbiddenDescription,
  forbiddenMessages,
  passthroughRequestErrorCodes,
  planLimitMessages,
  requestErrorTemplates,
} from '@/service/request-error-codes'

/**
 * Framework codes that only name the HTTP status, such as Werkzeug's `not_found` (`forbidden` is
 * cataloged instead). Their server message names what failed in English, so the caller's
 * translated fallback comes first and the server message replaces only generic text.
 */
const genericRequestErrorCodes = [
  'bad_request',
  'conflict',
  'internal_server_error',
  'method_not_allowed',
  'not_found',
  'request_entity_too_large',
  'too_many_requests',
  'unauthorized',
  'unknown',
  'unprocessable_entity',
] as const

const internal = path.resolve(import.meta.dirname, '../../../go-api/internal')
const source = (file: string) => readFileSync(path.join(internal, file), 'utf8')

// Keep the Go expression beside a sample for values supplied by the request.
const dynamicTemplates = {
  file_extension_blocked: [
    'knowledge/transport/uploads.go',
    '"File extension \'" + strings.ToLower(path.Ext(input.Name)) + "\' is not allowed for security reasons"',
    "File extension '.exe' is not allowed for security reasons",
  ],
  invalid_metadata: [
    'knowledge/transport/document_reads.go',
    '"Invalid metadata value: "+field',
    'Invalid metadata value: sample',
  ],
  network_access_unsupported_access_points: [
    'identity/usecase/network_app.go',
    '"Unsupported access points for this app: "+strings.Join(unsupported, ", ")+"."',
    'Unsupported access points for this app: a, b.',
  ],
  network_access_unsupported_app_mode: [
    'identity/domain/network.go',
    '"Network access control is not supported for app mode \'"+a.Mode+"\'."',
    "Network access control is not supported for app mode 'sample'.",
  ],
} as const

// These descriptions use the existing server-text fallback. Keep this list closed
// so a new Console or Web error requires an explicit translation decision.
const serverText = [
  'Access denied.',
  'Agent DSL import permission is required to import an Agent App',
  'Dataset api access is not enabled.',
  'Dataset operators cannot change the dataset permissions.',
  'Email notifications are not available.',
  'Forbidden',
  'No permission to remove member.',
  'No permission to update member.',
  'OAuth context belongs to another provider',
  'Only workspace owners may delete workflow run archives.',
  'Only workspace owners may manage resource access tokens.',
  'Plugin changed during OAuth authorization; restart authorization',
  'Resource access token is not allowed to access this app.',
  'Selected resource is unavailable.',
  'Selected workspace is unavailable.',
  'Service API end-user access is unavailable for apps that require EndUser authentication.',
  'Social OAuth login is disabled.',
  'The API key is not authorized to access this knowledge base.',
  'The OAuth context is missing, expired or invalid.',
  'The capacity of the vector space has reached the limit of your subscription.',
  'The resource access token is not authorized to access this knowledge base.',
  'This feature requires a paid plan.',
  'You do not have permission to access this dataset',
  'You do not have permission to access this resource.',
  'You do not have permission to manage model providers.',
  "You don't have the permission to access the requested resource.",
  'You may not read or change who opens this app.',
  'csrf_mismatch',
]

function forbiddenReasons() {
  const raised = new Set<string>()
  const forbidden = /(?:403|http\.StatusForbidden),\s*"forbidden",\s*"([^"]+)"/g
  for (const file of readdirSync(internal, { recursive: true, encoding: 'utf8' })) {
    if (!file.endsWith('.go') || file.endsWith('_test.go')) continue
    if (file.split(path.sep).includes('sqlc')) continue
    // The standalone OpenAPI and internal DSL endpoints do not use the Web translator.
    if (/^(?:openapi|open|open_app|inner_dsl)\.go$/.test(path.basename(file))) continue
    for (const match of source(file).matchAll(forbidden)) raised.add(match[1]!)
  }
  return raised
}

const raised = forbiddenReasons()
// Invitations use workspace_member_limit_reached. The annotation quota is outside the
// retained product scope. Older versions of the Console still use both translations.
const currentPlanMessages = Object.entries(planLimitMessages)
  .filter(([, key]) => key !== 'members' && key !== 'annotation')
  .map(([message]) => message)

const documentedCodes = [
  ...new Set(
    [consoleErrorMaps, webErrorMaps].flatMap((errorMaps) =>
      Object.values(errorMaps).flatMap((errorMap) => Object.keys(errorMap)),
    ),
  ),
].sort()

const catalogKeys = Object.keys(requestErrors)
  .filter((key) => key.startsWith('code.'))
  .map((key) => key.slice('code.'.length))
  .sort()

describe('request error codes', () => {
  it('lists exactly the codes the English catalog translates', () => {
    expect([...catalogedRequestErrorCodes].sort()).toEqual(catalogKeys)
  })

  it('gives every code one treatment', () => {
    const codes = [
      ...catalogedRequestErrorCodes,
      ...passthroughRequestErrorCodes,
      ...genericRequestErrorCodes,
    ]
    expect(codes.filter((code, index) => codes.indexOf(code) !== index)).toEqual([])
  })

  it('gives every code the console and web app contracts document a treatment', () => {
    const handled = new Set<string>([
      ...catalogedRequestErrorCodes,
      ...passthroughRequestErrorCodes,
      ...genericRequestErrorCodes,
    ])
    expect(documentedCodes.filter((code) => !handled.has(code))).toEqual([])
  })

  it('translates every plan-limit text the console checks answer with', () => {
    for (const message of currentPlanMessages) expect(raised).toContain(message)
    expect(Object.values(planLimitMessages).sort()).toEqual(
      Object.keys(requestErrors)
        .filter((key) => key.startsWith('planLimit.'))
        .map((key) => key.slice('planLimit.'.length))
        .sort(),
    )
  })

  it('matches every templated sentence the backend writes and translates it', () => {
    const samples: Record<string, string> = {}
    for (const [code, [file, expression, sample]] of Object.entries(dynamicTemplates)) {
      expect(source(file), file).toContain(expression)
      samples[code] = sample
    }
    for (const file of ['identity/domain/email_token.go', 'identity/usecase/deletion.go']) {
      const rateLimit = /Reject\(429, "([^"]+_rate_limit_exceeded)", "([^"]+)"\)/g
      for (const match of source(file).matchAll(rateLimit)) samples[match[1]!] = match[2]!
    }
    // The retained Console returns a fixed duplicate-name error. Keep the historical
    // parameterized sentence translatable for older deployments.
    expect(source('knowledge/domain/dataset.go')).toContain(
      '"dataset_name_duplicate", "The dataset name already exists. Please modify your dataset name."',
    )
    samples.dataset_name_duplicate = 'Dataset with name sample already exists.'
    expect(Object.keys(samples).sort()).toEqual(Object.keys(requestErrorTemplates).sort())
    for (const [code, pattern] of Object.entries(requestErrorTemplates)) {
      expect(samples[code], code).toMatch(pattern)
    }
    expect(
      Object.keys(requestErrors)
        .filter((key) => key.startsWith('template.'))
        .map((key) => key.slice('template.'.length))
        .sort(),
    ).toEqual(Object.keys(requestErrorTemplates).sort())
  })

  it('accounts for every fixed forbidden reason the console and web app raise', () => {
    const expected = [
      ...currentPlanMessages,
      // Standalone WebApp login is no longer served.
      ...Object.entries(forbiddenMessages)
        .filter(([, key]) => key !== 'webAppOriginNotAllowed')
        .map(([message]) => message),
      defaultForbiddenDescription,
      ...serverText,
    ]
    expect([...raised].sort()).toEqual(expected.sort())
    expect(Object.values(forbiddenMessages).sort()).toEqual(
      Object.keys(requestErrors)
        .filter((key) => key.startsWith('forbidden.'))
        .map((key) => key.slice('forbidden.'.length))
        .sort(),
    )
  })
})
