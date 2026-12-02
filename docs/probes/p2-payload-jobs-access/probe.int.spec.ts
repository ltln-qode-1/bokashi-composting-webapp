/**
 * Probe P2 (BCW-145): jobs access defaults and job-driven write on Payload 3.94.2.
 *
 * Standalone: this repo has no Payload dependency, so this file is not wired
 * into apps/web. See README.md for setup and what to record.
 */
import { getPayload, type Payload } from 'payload'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'

import config from '@payload-config'

let payload: Payload

beforeAll(async () => {
  payload = await getPayload({ config })
})

afterAll(async () => {
  await payload.db.destroy?.()
})

describe('P2 default jobs access', () => {
  it('records the default queue, run and cancel access', async () => {
    const access = payload.config.jobs?.access
    console.info('P2 access.queue:', String(access?.queue))
    console.info('P2 access.run:', String(access?.run))
    console.info('P2 access.cancel:', String(access?.cancel))
    expect(access).toBeDefined()
  })
})

describe('P2 SP-13: job for a demoted publisher', () => {
  async function setup() {
    const publisher = await payload.create({
      collection: 'users',
      data: {
        email: 'qa+p2@example.test',
        password: process.env.PROBE_USER_PASSWORD ?? crypto.randomUUID(),
        role: 'editor',
      },
    })
    const page = await payload.create({
      collection: 'pages',
      data: { title: 'p2', _status: 'draft' },
      draft: true,
    })
    return { publisher, page }
  }

  it('records the write with the default overrideAccess', async () => {
    const { publisher, page } = await setup()
    await payload.update({
      collection: 'pages',
      id: page.id,
      data: { _status: 'published' },
      user: publisher,
    })
    const after = await payload.findByID({ collection: 'pages', id: page.id, draft: true })
    console.info('P2 default overrideAccess, status:', after._status)
    expect(after._status).toBeDefined()
  })

  it('does not change status when overrideAccess is false', async () => {
    const { publisher, page } = await setup()
    await expect(
      payload.update({
        collection: 'pages',
        id: page.id,
        data: { _status: 'published' },
        user: publisher,
        overrideAccess: false,
      }),
    ).rejects.toThrow()
    const after = await payload.findByID({ collection: 'pages', id: page.id, draft: true })
    expect(after._status).toBe('draft')
  })

  it('a queued publish task for the demoted user leaves status unchanged', async () => {
    const { publisher, page } = await setup()
    await payload.jobs.queue({
      task: 'publishPage',
      input: { pageId: page.id, userId: publisher.id },
    })
    await payload.jobs.run()
    const after = await payload.findByID({ collection: 'pages', id: page.id, draft: true })
    expect(after._status).toBe('draft')
  })
})
