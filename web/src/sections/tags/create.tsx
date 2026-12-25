import { useMutation, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useId, useState } from "react";
import { Link, useNavigate } from "react-router";
import type { Embed } from "@/api/gen/reply";
import type { CreateTag, Tag } from "@/api/gen/tags";
import { useApi } from "@/app/api";
import { latest, useInstall } from "@/app/form-base";
import { t } from "@/app/strings";
import { trimEmbed } from "@/components/embed-model";
import { Check, Problem } from "@/components/form";
import { Button } from "@/components/ui/button";
import { BackLink } from "./back";
import { BodyField, EmbedPart, NameField, RolesField, TagPreview } from "./fields";
import { bodyOk, createPath, listKey, listPath, nameOk, rolesOk, tagKey, tagPage } from "./model";

// A new tag: its name, body, embed, allowed roles and whether its prefix calls are deleted; the server's
// refusal shows above the buttons.

/** /m/tags/new. */
export function NewTagPage() {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  const navigate = useNavigate();
  const id = useId();
  const [name, setName] = useState("");
  const [content, setContent] = useState("");
  const [embed, setEmbed] = useState<Embed | null>(null);
  const [roles, setRoles] = useState<readonly string[]>([]);
  const [deleteCall, setDeleteCall] = useState(false);
  const create = useMutation({
    mutationFn: (body: CreateTag) => api.send<Tag>("POST", createPath, body),
    onSuccess: async (tag) => {
      await install(
        tagKey(tag.id),
        latest(tag, (x) => x.updatedAt),
      );
      await queryClient.invalidateQueries({ queryKey: listKey });
      await navigate(tagPage(tag.id), { replace: true });
    },
  });
  const ready = nameOk(name) && bodyOk(content, embed) && rolesOk(roles) && !create.isPending;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      const body: CreateTag = { name: name.trim(), content, allowedRoles: [...roles], deleteCall };
      const sent = embed === null ? null : trimEmbed(embed);
      if (sent !== null) {
        body.embed = sent;
      }
      create.mutate(body);
    }
  };
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div className="flex flex-col gap-3">
        <BackLink />
        <h1 className="font-semibold text-2xl">{t("tags.new")}</h1>
      </div>
      <form onSubmit={submit} className="flex flex-col gap-4 rounded-lg border p-4 md:p-6">
        <NameField id={`${id}-name`} label={t("tags.name")} value={name} onChange={setName} />
        <BodyField id={`${id}-body`} label={t("tags.body")} value={content} onChange={setContent} />
        <EmbedPart id={`${id}-embed`} value={embed} refused={create.isError} onChange={setEmbed} />
        <TagPreview content={content} embed={embed} />
        <RolesField id={`${id}-roles`} value={roles} onChange={setRoles} />
        <Check
          id={`${id}-delete`}
          label={t("tags.deleteCall")}
          value={deleteCall}
          onChange={setDeleteCall}
        />
        {create.isError && <Problem error={create.error} />}
        <div className="flex justify-end gap-2">
          <Button asChild variant="outline" size="sm">
            <Link to={listPath}>{t("tags.cancel")}</Link>
          </Button>
          <Button type="submit" size="sm" disabled={!ready}>
            {t("tags.create")}
          </Button>
        </div>
      </form>
    </div>
  );
}
