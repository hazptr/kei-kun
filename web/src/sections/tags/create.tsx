import { useId } from "react";
import { Link } from "react-router";
import type { CreateTag, Tag } from "@/api/gen/tags";
import { useApi } from "@/app/api";
import { RecordPage, usePageForm } from "@/app/record";
import { t } from "@/app/strings";
import { Problem } from "@/components/form";
import { Button } from "@/components/ui/button";
import { Back } from "./back";
import { NameField, TagFields } from "./fields";
import {
  createPath,
  type Draft,
  draftOk,
  listPath,
  nameOk,
  sentDraft,
  tagPage,
  tags,
} from "./model";

// A new tag: its name and TagFields. A refusal shows at its fields, one naming none above the buttons.

interface NewDraft extends Draft {
  readonly name: string;
}

const empty: NewDraft = { name: "", content: "", embed: null, allowedRoles: [], deleteCall: false };
const blank = () => empty;
const newOk = (draft: NewDraft) => nameOk(draft.name) && draftOk(draft);

/** /m/tags/new. */
export function NewTagPage() {
  const api = useApi();
  const id = useId();
  const form = usePageForm<Tag | null, NewDraft, Tag>({
    kind: tags,
    current: null,
    fields: blank,
    ok: newOk,
    save: (draft) => {
      const body: CreateTag = { name: draft.name.trim(), ...sentDraft(draft) };
      return api.send<Tag>("POST", createPath, body);
    },
    onSaved: (tag, open) => open(tagPage(tag.id), { replace: true }),
  });
  return (
    <RecordPage back={<Back />} title={t("tags.new")} form={form}>
      <form {...form.element} className="rounded-lg border p-4 md:p-6">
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
            <Button type="submit" size="sm" disabled={!form.ready}>
              {t("tags.create")}
            </Button>
          </div>
        </fieldset>
      </form>
    </RecordPage>
  );
}
