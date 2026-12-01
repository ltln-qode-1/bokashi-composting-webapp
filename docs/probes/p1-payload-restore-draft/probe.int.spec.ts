/**
 * Probe P1 (BCW-142): restore and draft write behaviour on Payload 3.94.2.
 *
 * Standalone: this repo has no Payload dependency, so this file is not wired
 * into apps/web. Run it in a scratch project with payload@3.94.2, a Postgres
 * adapter and a `pages` collection with `versions: { drafts: true }`.
 * See README.md for setup and what to record.
 */
import { getPayload, type Payload } from 'payload'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'

import config from '@payload-config'

const COLLECTION = 'pages' as const

let payload: Payload

beforeAll(async () => {
  payload = await getPayload({ config })
})

afterAll(async () => {
  await payload.db.destroy?.()
})

async function publishV1DraftV2() {
  const doc = await payload.create({
    collection: COLLECTION,
    data: { title: 'v1', _status: 'published' },
  })
  await payload.update({
    collection: COLLECTION,
    id: doc.id,
    data: { title: 'v2' },
    draft: true,
  })
  const versions = await payload.findVersions({
    collection: COLLECTION,
    where: { parent: { equals: doc.id } },
    sort: 'createdAt',
  })
  const v1 = versions.docs.find((v) => v.version.title === 'v1')
  if (!v1) throw new Error('v1 version row missing')
  return { id: doc.id, v1VersionId: v1.id }
}

describe('P1 copy path: write the old version payload as a draft', () => {
  it('leaves the published document unchanged until publish', async () => {
    const { id, v1VersionId } = await publishV1DraftV2()

    const old = await payload.findVersionByID({
      collection: COLLECTION,
      id: v1VersionId,
    })
    const { _status, id: _id, createdAt, updatedAt, ...content } = old.version
    await payload.update({
      collection: COLLECTION,
      id,
      data: content,
      draft: true,
    })

    // A read without the draft flag is the live document.
    const live = await payload.findByID({ collection: COLLECTION, id })
    expect(live._status).toBe('published')
    console.info('P1 copy path live title:', live.title)

    const draft = await payload.findByID({ collection: COLLECTION, id, draft: true })
    expect(draft.title).toBe('v1')

    await payload.update({
      collection: COLLECTION,
      id,
      data: { _status: 'published' },
    })
    const after = await payload.findByID({ collection: COLLECTION, id })
    expect(after.title).toBe('v1')
  })
})

describe('P1 restore path: payload.restoreVersion', () => {
  it('records whether restoreVersion touches the live document', async () => {
    const { id, v1VersionId } = await publishV1DraftV2()

    await payload.restoreVersion({ collection: COLLECTION, id: v1VersionId })

    const live = await payload.findByID({ collection: COLLECTION, id })
    console.info('P1 restore live title:', live.title, 'status:', live._status)
    expect(live.title).toBeDefined()
  })

  it('records restoreVersion with draft: true', async () => {
    const { id, v1VersionId } = await publishV1DraftV2()

    await payload.restoreVersion({
      collection: COLLECTION,
      id: v1VersionId,
      draft: true,
    })

    const live = await payload.findByID({ collection: COLLECTION, id })
    console.info('P1 restore(draft) live title:', live.title, 'status:', live._status)
    expect(live.title).toBeDefined()
  })
})
