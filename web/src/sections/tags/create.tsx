import { useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useId } from "react";
import { Link, useNavigate } from "react-router";
import type { CreateTag, Tag } from "@/api/gen/tags";
import { useApi } from "@/app/api";
import { latest, useInstall, useRecordForm } from "@/app/form-base";
import { t } from "@/app/strings";
import { Problem } from "@/components/form";
import { Button } from "@/components/ui/button";
import { BackLink } from "./back";
import { NameField, TagFields } from "./fields";
import {
  createPath,
  type Draft,
  draftOk,
  listKey,
  listPath,
  nameOk,
  sentDraft,
  tagKey,
  tagPage,
} from "./model";
import { useRefusedFocus } from "./refused-focus";

// A new tag: its name and TagFields. A refusal shows at its fields, one naming none above the buttons.

interface NewDraft extends Draft {
  readonly name: string;
}

const empty: NewDraft = { name: "", content: "", embed: null, allowedRoles: [], deleteCall: false };
const blank = () => empty;

/** /m/tags/new. */
export function NewTagPage() {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  const navigate = useNavigate();
  const id = useId();
  const form = useRecordForm<Tag | null, NewDraft, Tag>({
    current: null,
    fields: blank,
    save: (draft) => {
      const body: CreateTag = { name: draft.name.trim(), ...sentDraft(draft) };
      return api.send<Tag>("POST", createPath, body);
    },
    onSaved: async (tag) => {
      await install(
        tagKey(tag.id),
        latest(tag, (x) => x.updatedAt),
      );
      await queryClient.invalidateQueries({ queryKey: listKey });
      await navigate(tagPage(tag.id), { replace: true });
    },
  });
  const ready = nameOk(form.value.name) && draftOk(form.value) && form.ready;
  const focus = useRefusedFocus(form.saving, form.errors);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      focus.saves();
      form.submit();
    }
  };
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div className="flex flex-col gap-3">
        <BackLink />
        <h1 className="font-semibold text-2xl">{t("tags.new")}</h1>
      </div>
      <form ref={focus.form} onSubmit={submit} className="rounded-lg border p-4 md:p-6">
        <fieldset
          disabled={form.saving}
          className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-70"
        >
          <NameField
            id={`${id}-name`}
            label={t("tags.name")}
            value={form.value.name}
            errors={form.errors.name}
            onChange={(name) => form.change({ name })}
          />
          <TagFields id={id} value={form.value} errors={form.errors} onChange={form.change} />
          {form.problem !== null && <Problem error={form.problem} />}
          <div className="flex justify-end gap-2">
            <Button asChild variant="outline" size="sm">
              <Link to={listPath}>{t("tags.cancel")}</Link>
            </Button>
            <Button type="submit" size="sm" disabled={!ready}>
              {t("tags.create")}
            </Button>
          </div>
        </fieldset>
      </form>
    </div>
  );
}
