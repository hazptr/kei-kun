import { useId } from "react";
import { Link, useNavigate } from "react-router";
import type { CreateTag, Tag } from "@/api/gen/tags";
import { useApi } from "@/app/api";
import { useRecordForm } from "@/app/form-base";
import { RecordPage, useStored } from "@/app/record";
import { useSubmit } from "@/app/refused-focus";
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

/** /m/tags/new. */
export function NewTagPage() {
  const api = useApi();
  const stored = useStored(tags);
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
      await stored(tag);
      await navigate(tagPage(tag.id), { replace: true });
    },
  });
  const ready = nameOk(form.value.name) && draftOk(form.value) && form.ready;
  const submit = useSubmit(form, ready);
  return (
    <RecordPage back={<Back />} title={t("tags.new")}>
      <form {...submit} className="rounded-lg border p-4 md:p-6">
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
    </RecordPage>
  );
}
