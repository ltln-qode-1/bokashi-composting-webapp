/**
 * Probe P3 (BCW-150): array row ids, step table name, step_id uniqueness on
 * Payload 3.94.2. Standalone, see README.md.
 */
import { getPayload, type Payload } from 'payload'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'

import config from '@payload-config'

const COLLECTION = 'tutorials' as const

type Row = { id: string }

let payload: Payload

beforeAll(async () => {
  payload = await getPayload({ config })
})

afterAll(async () => {
  await payload.db.destroy?.()
})

describe('P3 array row ids', () => {
  it('records whether row ids survive an update', async () => {
    const doc = await payload.create({
      collection: COLLECTION,
      data: { title: 'p3', steps: [{ stepId: 'a' }, { stepId: 'b' }] },
    })
    const ids = doc.steps.map((s: Row) => s.id)

    const kept = await payload.update({
      collection: COLLECTION,
      id: doc.id,
      data: { steps: doc.steps },
    })
    console.info('P3 ids kept when sent back:', ids, kept.steps.map((s: Row) => s.id))

    const regenerated = await payload.update({
      collection: COLLECTION,
      id: doc.id,
      data: { steps: [{ stepId: 'a' }, { stepId: 'b' }] },
    })
    console.info('P3 ids when omitted:', regenerated.steps.map((s: Row) => s.id))
    expect(kept.steps.map((s: Row) => s.id)).toEqual(ids)
  })
})

describe('P3 table names', () => {
  it('records the step table and its version table', async () => {
    const tables = Object.keys(payload.db.tables ?? {}).filter((t) => t.includes('steps'))
    console.info('P3 step tables:', tables)
    expect(tables.length).toBeGreaterThan(0)
  })
})

describe('P3 stepId uniqueness', () => {
  const outcome = (p: Promise<unknown>) =>
    p.then(
      () => 'accepted',
      (e: Error) => `rejected: ${e.message}`,
    )

  it('records whether a duplicate stepId in one document is rejected', async () => {
    const result = await outcome(
      payload.create({
        collection: COLLECTION,
        data: { title: 'dup', steps: [{ stepId: 'x' }, { stepId: 'x' }] },
      }),
    )
    console.info('P3 duplicate within document:', result)
    expect(result).toBeDefined()
  })

  it('records whether the same stepId in two documents is rejected', async () => {
    await payload.create({
      collection: COLLECTION,
      data: { title: 'one', steps: [{ stepId: 'y' }] },
    })
    const result = await outcome(
      payload.create({
        collection: COLLECTION,
        data: { title: 'two', steps: [{ stepId: 'y' }] },
      }),
    )
    console.info('P3 duplicate across documents:', result)
    expect(result).toBeDefined()
  })
})
