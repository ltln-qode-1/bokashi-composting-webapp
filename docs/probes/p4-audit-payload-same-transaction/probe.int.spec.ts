/**
 * Probe P4 (BCW-153): audit insert and Payload write in one transaction on
 * Payload 3.94.2. Standalone, see README.md.
 */
import {
  commitTransaction,
  getPayload,
  initTransaction,
  killTransaction,
  type Payload,
  type PayloadRequest,
} from 'payload'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'

import config from '@payload-config'

let payload: Payload

beforeAll(async () => {
  payload = await getPayload({ config })
})

afterAll(async () => {
  await payload.db.destroy?.()
})

function auditWrite(marker: string, req?: PayloadRequest) {
  return payload.create({
    collection: 'audit-log',
    data: { action: 'probe', target: marker },
    req,
  })
}

async function counts(marker: string) {
  const pages = await payload.find({ collection: 'pages', where: { title: { equals: marker } } })
  const logs = await payload.find({ collection: 'audit-log', where: { target: { equals: marker } } })
  return { pages: pages.totalDocs, logs: logs.totalDocs }
}

describe('P4 shared transaction', () => {
  it('rolls back both writes when they share req', async () => {
    const marker = `p4-joined-${Date.now()}`
    const req = { payload } as PayloadRequest
    await initTransaction(req)
    try {
      await payload.create({ collection: 'pages', data: { title: marker }, req })
      await auditWrite(marker, req)
      throw new Error('forced failure')
    } catch {
      await killTransaction(req)
    }
    const c = await counts(marker)
    console.info('P4 joined, after rollback:', c)
    expect(c).toEqual({ pages: 0, logs: 0 })
  })

  it('commits both writes when they share req and it succeeds', async () => {
    const marker = `p4-commit-${Date.now()}`
    const req = { payload } as PayloadRequest
    await initTransaction(req)
    await payload.create({ collection: 'pages', data: { title: marker }, req })
    await auditWrite(marker, req)
    await commitTransaction(req)
    expect(await counts(marker)).toEqual({ pages: 1, logs: 1 })
  })

  it('records what survives when the audit write does not pass req', async () => {
    const marker = `p4-split-${Date.now()}`
    const req = { payload } as PayloadRequest
    await initTransaction(req)
    try {
      await payload.create({ collection: 'pages', data: { title: marker }, req })
      await auditWrite(marker)
      throw new Error('forced failure')
    } catch {
      await killTransaction(req)
    }
    const c = await counts(marker)
    console.info('P4 split, after rollback:', c)
    expect(c.pages).toBe(0)
  })
})
