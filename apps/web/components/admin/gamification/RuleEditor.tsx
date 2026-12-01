"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useMemo, useState } from "react";
import { gamification } from "@/content/gamification";
import { ApiError } from "@/lib/api";
import { ConfirmDialog } from "../users/ConfirmDialog";
import { ConditionBuilder } from "./ConditionBuilder";
import { Field, btnOutline, btnPrimary, inputCls } from "./Field";
import { PublishPanel } from "./PublishPanel";
import {
  LIMITS,
  blankRule,
  fieldName,
  fromLocalInput,
  groupDetails,
  hasErrors,
  splitList,
  toLocalInput,
  validateRule,
  validationDetails,
} from "./rule";
import { rulesApi, useRuleDetail } from "./useRules";
import type { FieldErrors, RuleBody, RuleDetail, RuleKind } from "./types";

const t = gamification.editor;
const KINDS: RuleKind[] = ["badge", "challenge", "streak"];
const card = "flex flex-col gap-4 rounded-bk-card bg-bk-surface p-5";
const sectionTitle = "m-0 text-lg font-bold";

/** The body to edit: the open draft, else the newest published or retired version. */
function startingBody(rule: RuleDetail): RuleBody {
  const v = rule.versions.find((x) => x.status === "draft") ?? rule.versions[0];
  return v ? (v.body as unknown as RuleBody) : blankRule(rule.kind);
}

/** Drops an empty window and trims text so what is saved equals what was validated. */
function normalize(b: RuleBody): RuleBody {
  const out: RuleBody = { ...b, id: b.id.trim(), event: b.event.trim() };
  if (out.window && !out.window.startsAt && !out.window.endsAt) delete out.window;
  if (out.kind !== "challenge") delete out.window;
  if (out.kind !== "streak") delete out.streak;
  if (out.reward.type === "badge") out.reward = { type: "badge", badgeId: out.reward.badgeId?.trim() ?? "" };
  else out.reward = { type: "points", points: out.reward.points };
  return out;
}

/** S1 badge builder, S2 challenge editor and S3 streak settings in one form, plus S5 and S7 for an existing rule. */
export function RuleEditor({ ruleId }: { ruleId?: string }) {
  const isNew = !ruleId;
  const router = useRouter();
  const { data: loaded, setData: setLoaded, loading, failed, reload } = useRuleDetail(ruleId ?? null);

  const [body, setBody] = useState<RuleBody>(() => blankRule("badge"));
  const [savedJson, setSavedJson] = useState<string>(() => JSON.stringify(normalize(blankRule("badge"))));
  const [touched, setTouched] = useState(false);
  const [serverErrors, setServerErrors] = useState<FieldErrors>({});
  const [saving, setSaving] = useState(false);
  const [notice, setNotice] = useState<{ tone: "ok" | "error"; text: string } | null>(null);
  const [retiring, setRetiring] = useState(false);
  const [retireError, setRetireError] = useState<string | null>(null);

  useEffect(() => {
    if (!loaded) return;
    const next = startingBody(loaded);
    setBody(next);
    setSavedJson(JSON.stringify(normalize(next)));
  }, [loaded]);

  const clientErrors = useMemo(() => (touched ? validateRule(normalize(body), isNew) : {}), [touched, body, isNew]);
  const errors: FieldErrors = { ...serverErrors, ...clientErrors };
  const dirty = JSON.stringify(normalize(body)) !== savedJson;

  const edit = (patch: Partial<RuleBody>) => {
    setBody((b) => ({ ...b, ...patch }));
    setServerErrors({});
    setNotice(null);
  };

  const setKind = (kind: RuleKind) => {
    setBody((b) => ({ ...blankRule(kind), id: b.id, event: b.event }));
    setServerErrors({});
  };

  const save = async () => {
    setTouched(true);
    const clean = normalize(body);
    if (hasErrors(validateRule(clean, isNew))) {
      setNotice(null);
      return;
    }
    setSaving(true);
    setNotice(null);
    setServerErrors({});
    try {
      if (!ruleId) {
        const created = await rulesApi.create({ ...clean, version: 1 });
        router.replace(`/admin/gamification/${created.id}`);
        return;
      }
      const draftVersion = loaded && loaded.draftVersion > 0 ? loaded.draftVersion : (loaded?.currentVersion ?? 0) + 1;
      const next = await rulesApi.saveDraft(ruleId, { ...clean, version: draftVersion });
      setLoaded(next);
      setNotice({ tone: "ok", text: t.saved });
    } catch (err) {
      const details = validationDetails(err);
      if (details) setServerErrors(groupDetails(details));
      else if (err instanceof ApiError && err.status === 409) setNotice({ tone: "error", text: t.exists });
      else if (err instanceof ApiError && err.status === 403) setNotice({ tone: "error", text: t.forbidden });
      else setNotice({ tone: "error", text: t.saveFailed });
    } finally {
      setSaving(false);
    }
  };

  const retire = async () => {
    if (!ruleId) return;
    setSaving(true);
    setRetireError(null);
    try {
      await rulesApi.retire(ruleId);
      router.replace("/admin/gamification");
    } catch {
      setRetireError(gamification.publish.retireFailed);
      setSaving(false);
    }
  };

  const back = (
    <Link href="/admin/gamification" className="inline-flex min-h-touch items-center text-sm font-semibold text-bk-primary-dark underline">
      {t.back}
    </Link>
  );

  if (!isNew && loading && !loaded) {
    return (
      <p role="status" className="m-0 text-sm text-bk-muted">
        {t.loading}
      </p>
    );
  }
  if (!isNew && !loaded) {
    const missing = failed instanceof ApiError && failed.status === 404;
    return (
      <div className="flex flex-col items-start gap-3">
        {back}
        <div role="alert" className="flex flex-wrap items-center gap-3 rounded-bk-sm bg-bk-accent-tint px-4 py-3 text-[13px] text-bk-accent-dark">
          <span>{missing ? t.notFound : t.loadFailed}</span>
          {!missing && (
            <button type="button" onClick={() => void reload()} className={btnOutline}>
              {t.retry}
            </button>
          )}
        </div>
      </div>
    );
  }

  const kind = body.kind;
  const isChallenge = kind === "challenge";
  const isStreak = kind === "streak";
  const repeats = isChallenge ? (["once", "once_per_window", "unlimited"] as const) : (["once", "unlimited"] as const);
  const problems = Object.entries(errors);
  const summaryTitle = Object.keys(serverErrors).length ? t.serverProblems : t.problems;

  return (
    <div className="flex flex-col gap-5" data-testid={ruleId ? `rule-editor-${ruleId}` : "rule-editor-new"}>
      <div className="flex flex-col items-start gap-1.5">
        {back}
        <h1 className="m-0 text-[28px] font-bold leading-9">{isNew ? t.newHeading : body.id}</h1>
        <p className="m-0 text-sm leading-5 text-bk-muted">{gamification.kindHint[kind]}</p>
      </div>

      {problems.length > 0 && (
        <div role="alert" className="rounded-bk-sm bg-bk-accent-tint px-4 py-3 text-[13px] text-bk-accent-dark">
          <p className="m-0 font-semibold">{summaryTitle}</p>
          <ul className="m-0 mt-1 list-disc pl-5">
            {problems.flatMap(([path, msgs]) => msgs.map((m) => <li key={`${path}|${m}`}>{`${fieldName(path)}: ${m}`}</li>))}
          </ul>
        </div>
      )}

      <form
        className="flex flex-col gap-5"
        noValidate
        onSubmit={(ev) => {
          ev.preventDefault();
          void save();
        }}
      >
        <section aria-labelledby="rule-basics" className={card}>
          <h2 id="rule-basics" className={sectionTitle}>
            {gamification.kinds[kind]}
          </h2>
          <div className="grid gap-4 md:grid-cols-2">
            <Field label={t.kindLabel}>
              {(ctl) => (
                <select {...ctl} value={kind} disabled={!isNew} onChange={(ev) => setKind(ev.target.value as RuleKind)} className={inputCls}>
                  {KINDS.map((k) => (
                    <option key={k} value={k}>
                      {gamification.kinds[k]}
                    </option>
                  ))}
                </select>
              )}
            </Field>
            <Field label={t.keyLabel} help={t.keyHelp} errors={errors["body.id"]}>
              {(ctl) => (
                <input {...ctl} type="text" value={body.id} disabled={!isNew} onChange={(ev) => edit({ id: ev.target.value })} className={inputCls} />
              )}
            </Field>
            <Field label={t.eventLabel} help={t.eventHelp} errors={errors["body.event"]}>
              {(ctl) => <input {...ctl} type="text" value={body.event} onChange={(ev) => edit({ event: ev.target.value })} className={inputCls} />}
            </Field>
            <Field label={t.repeatLabel} errors={errors["body.repeatability"]}>
              {(ctl) => (
                <select {...ctl} value={body.repeatability} onChange={(ev) => edit({ repeatability: ev.target.value as RuleBody["repeatability"] })} className={inputCls}>
                  {repeats.map((r) => (
                    <option key={r} value={r}>
                      {t.repeats[r]}
                    </option>
                  ))}
                </select>
              )}
            </Field>
            <Field label={t.tagsLabel} help={t.listHelp}>
              {(ctl) => (
                <input
                  {...ctl}
                  type="text"
                  value={(body.filter?.tags ?? []).join(", ")}
                  onChange={(ev) => edit({ filter: { ...body.filter, tags: splitList(ev.target.value) } })}
                  className={inputCls}
                />
              )}
            </Field>
            <Field label={t.categoriesLabel} help={t.listHelp} errors={errors["body.filter"]}>
              {(ctl) => (
                <input
                  {...ctl}
                  type="text"
                  value={(body.filter?.categories ?? []).join(", ")}
                  onChange={(ev) => edit({ filter: { ...body.filter, categories: splitList(ev.target.value) } })}
                  className={inputCls}
                />
              )}
            </Field>
          </div>
        </section>

        <section aria-labelledby="rule-reward" className={card}>
          <h2 id="rule-reward" className={sectionTitle}>
            {t.rewardLabel}
          </h2>
          <div className="grid gap-4 md:grid-cols-2">
            <Field label={t.rewardLabel} errors={errors["body.reward.type"]}>
              {(ctl) => (
                <select
                  {...ctl}
                  value={body.reward.type}
                  onChange={(ev) =>
                    edit({ reward: ev.target.value === "points" ? { type: "points", points: 10 } : { type: "badge", badgeId: body.id } })
                  }
                  className={inputCls}
                >
                  {t.rewardTypes.map((r) => (
                    <option key={r.value} value={r.value}>
                      {r.label}
                    </option>
                  ))}
                </select>
              )}
            </Field>
            {body.reward.type === "badge" ? (
              <Field label={t.badgeIdLabel} errors={errors["body.reward.badgeId"]}>
                {(ctl) => (
                  <input {...ctl} type="text" value={body.reward.badgeId ?? ""} onChange={(ev) => edit({ reward: { type: "badge", badgeId: ev.target.value } })} className={inputCls} />
                )}
              </Field>
            ) : (
              <Field label={t.pointsLabel} errors={errors["body.reward.points"]}>
                {(ctl) => (
                  <input
                    {...ctl}
                    type="number"
                    min={1}
                    max={LIMITS.maxPoints}
                    value={body.reward.points === undefined || Number.isNaN(body.reward.points) ? "" : body.reward.points}
                    onChange={(ev) => edit({ reward: { type: "points", points: ev.target.value === "" ? NaN : Number(ev.target.value) } })}
                    className={inputCls}
                  />
                )}
              </Field>
            )}
          </div>
        </section>

        {isChallenge && (
          <section aria-labelledby="rule-window" className={card}>
            <h2 id="rule-window" className={sectionTitle}>
              {gamification.challenge.heading}
            </h2>
            <p className="m-0 text-[13px] text-bk-muted">{gamification.challenge.help}</p>
            <div className="grid gap-4 md:grid-cols-2">
              <Field label={gamification.challenge.startsAt} errors={errors["body.window"]}>
                {(ctl) => (
                  <input
                    {...ctl}
                    type="datetime-local"
                    value={toLocalInput(body.window?.startsAt)}
                    onChange={(ev) => edit({ window: { startsAt: fromLocalInput(ev.target.value), endsAt: body.window?.endsAt ?? "" } })}
                    className={inputCls}
                  />
                )}
              </Field>
              <Field label={gamification.challenge.endsAt}>
                {(ctl) => (
                  <input
                    {...ctl}
                    type="datetime-local"
                    value={toLocalInput(body.window?.endsAt)}
                    onChange={(ev) => edit({ window: { startsAt: body.window?.startsAt ?? "", endsAt: fromLocalInput(ev.target.value) } })}
                    className={inputCls}
                  />
                )}
              </Field>
            </div>
          </section>
        )}

        {isStreak && (
          <section aria-labelledby="rule-streak" className={card}>
            <h2 id="rule-streak" className={sectionTitle}>
              {gamification.streak.heading}
            </h2>
            <Field label={gamification.streak.graceLabel} help={gamification.streak.graceHelp} errors={errors["body.streak.graceHours"]}>
              {(ctl) => (
                <input
                  {...ctl}
                  type="number"
                  min={0}
                  max={LIMITS.maxGraceHours}
                  value={body.streak && !Number.isNaN(body.streak.graceHours) ? body.streak.graceHours : ""}
                  onChange={(ev) => edit({ streak: { tzSource: "account", graceHours: ev.target.value === "" ? NaN : Number(ev.target.value) } })}
                  className={inputCls}
                />
              )}
            </Field>
            <p data-testid="streak-timezone-rule" className="m-0 rounded-bk-sm bg-bk-surface-tint px-3 py-2 text-[13px] leading-5 text-bk-primary-dark">
              {gamification.streak.timezoneRule}
            </p>
          </section>
        )}

        <section aria-labelledby="rule-condition" className={card}>
          <h2 id="rule-condition" className={sectionTitle}>
            {gamification.condition.heading}
          </h2>
          <ConditionBuilder
            value={body.condition}
            path="body.condition"
            errors={errors}
            lockedType={isStreak ? "consecutive_days" : undefined}
            onChange={(condition) => edit({ condition })}
          />
        </section>

        <div className="flex flex-wrap items-center gap-3">
          <button type="submit" disabled={saving} className={btnPrimary}>
            {saving ? t.saving : t.saveDraft}
          </button>
          {!isNew && (
            <button
              type="button"
              disabled={saving}
              onClick={() => {
                setRetireError(null);
                setRetiring(true);
              }}
              className={btnOutline}
            >
              {gamification.publish.retire}
            </button>
          )}
          {notice && (
            <span role={notice.tone === "error" ? "alert" : "status"} className={`text-[13px] ${notice.tone === "error" ? "text-bk-accent-dark" : "text-bk-primary-dark"}`}>
              {notice.text}
            </span>
          )}
        </div>
      </form>

      {loaded && <PublishPanel rule={loaded} dirty={dirty} onChanged={setLoaded} />}

      {retiring && (
        <ConfirmDialog
          title={gamification.publish.retireTitle}
          body={gamification.publish.retireBody}
          okLabel={gamification.publish.retireOk}
          busy={saving}
          error={retireError}
          onConfirm={retire}
          onCancel={() => setRetiring(false)}
        />
      )}
    </div>
  );
}
