import { useMutation } from "@tanstack/react-query";
import { LoaderCircle, XIcon } from "lucide-react";
import { type FormEvent, useId, useRef, useState } from "react";
import {
  MaxSample,
  ReaderStateRunning,
  type ReadLine,
  type RuleInput,
  type Test,
  type Tested,
} from "@/api/gen/autoresp";
import { useApi } from "@/app/api";
import { t } from "@/app/strings";
import { EmbedPreview } from "@/components/embed";
import { type FieldErrors, fieldErrors } from "@/components/field-errors";
import { Counter, Labelled, Problem } from "@/components/form";
import { describedBy } from "@/components/problem-text";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { ReaderStatus, useChannels, useImageReader, useRoles } from "./fields";
import {
  answerOf,
  captureKeys,
  chars,
  noTag,
  testImageBody,
  testImagePath,
  testPath,
} from "./model";

/** What a test was run on: the unsaved rule and the message in `body`, or `file` in its place. */
interface Sample {
  readonly body: Test;
  readonly file: File | null;
}

/**
 * The Test box: a sample message (POST /test), or an image or a log in its place (POST /test-image), checked
 * against the unsaved rule by the bot's own matcher. The result goes as soon as anything it came
 * from changes. What the server refuses in the rule goes to `onRefused`, for the rule's fields.
 */
export function TestBox({
  rule,
  onRefused,
}: {
  readonly rule: RuleInput;
  readonly onRefused: (errs: FieldErrors) => void;
}) {
  const api = useApi();
  const id = useId();
  const [message, setMessage] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const canRead = useImageReader() === ReaderStateRunning;
  const body: Test = {
    matchType: rule.matchType,
    pattern: rule.pattern,
    ignoreCase: rule.ignoreCase,
    ...answerOf(rule),
    showExtension: rule.showExtension,
    message: file === null ? message : "",
  };
  const isCurrent = (s: Sample | undefined) =>
    s !== undefined && s.file === file && JSON.stringify(s.body) === JSON.stringify(body);
  const test = useMutation({
    mutationFn: (s: Sample) =>
      s.file === null
        ? api.send<Tested>("POST", testPath, s.body)
        : api.send<Tested>("POST", testImagePath, testImageBody(s.body, s.file)),
    // The latest render's: an answer to fields changed since marks nothing.
    onError: (err, tested) => {
      if (isCurrent(tested)) {
        onRefused(fieldErrors(err));
      }
    },
  });
  const current = isCurrent(test.variables);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    test.mutate({ body, file });
  };
  const removeFile = () => {
    setFile(null);
    if (picker.current !== null) {
      picker.current.value = "";
      picker.current.focus();
    }
  };
  const n = chars(message);
  const refused = current && test.isError ? fieldErrors(test.error) : {};
  return (
    <form onSubmit={submit} className="flex flex-col gap-4 rounded-lg border p-4 md:p-6">
      <h2 className="font-semibold text-lg">{t("autoresp.test")}</h2>
      <Labelled
        id={id}
        label={t("autoresp.message")}
        aside={<Counter id={`${id}-aside`} count={n} max={MaxSample} />}
        errors={refused.message}
      >
        <Textarea
          id={id}
          value={message}
          disabled={file !== null}
          aria-invalid={n > MaxSample || refused.message !== undefined}
          aria-describedby={describedBy(
            `${id}-aside`,
            refused.message !== undefined && `${id}-problem`,
          )}
          onChange={(e) => setMessage(e.target.value)}
        />
      </Labelled>
      <Labelled id={`${id}-file`} label={t("autoresp.file")} errors={undefined}>
        <div className="flex items-center gap-2">
          <Input
            ref={picker}
            id={`${id}-file`}
            type="file"
            accept={canRead ? ".txt,image/png,image/jpeg,image/webp" : ".txt"}
            aria-describedby={`${id}-reader`}
            onChange={(e) => setFile(e.target.files?.[0] ?? null)}
          />
          {file !== null && (
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label={t("autoresp.removeFile")}
              onClick={removeFile}
            >
              <XIcon aria-hidden />
            </Button>
          )}
        </div>
        <ReaderStatus id={`${id}-reader`} />
      </Labelled>
      <div className="flex justify-end">
        <Button
          type="submit"
          variant="outline"
          size="sm"
          disabled={
            rule.pattern.trim() === "" ||
            rule.tagId === noTag ||
            (file === null && n > MaxSample) ||
            test.isPending
          }
        >
          {test.isPending && <LoaderCircle aria-hidden className="animate-spin" />}
          {t("autoresp.test")}
        </Button>
      </div>
      <div aria-live="polite" className="flex flex-col gap-4 empty:hidden">
        {current && test.isError && <Problem error={test.error} />}
        {current && test.isSuccess && (
          <>
            <Result result={test.data} />
            {file !== null && <TextRead lines={test.data.lines} />}
          </>
        )}
      </div>
    </form>
  );
}

/** What was read in the tested file: each line and, in an image, how sure the reader is of it. */
function TextRead({ lines }: { readonly lines: readonly ReadLine[] }) {
  return (
    <section aria-label={t("autoresp.textRead")} className="flex flex-col gap-1.5">
      <h3 className="font-medium text-sm">{t("autoresp.textRead")}</h3>
      {lines.length === 0 ? (
        <p className="text-muted-foreground text-sm">{t("autoresp.noText")}</p>
      ) : (
        <ol className="flex max-h-80 flex-col gap-1 overflow-y-auto rounded-md bg-muted p-3 text-sm">
          {lines.map((l, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: a result's lines never change or move
            <li key={i} className="flex items-baseline gap-3">
              <span className="min-w-0 flex-1 whitespace-pre-wrap break-words font-mono">
                {l.text}
              </span>
              {l.confidence !== null && (
                <span className="text-muted-foreground text-xs tabular-nums">
                  {t("autoresp.confidence", { percent: Math.round(l.confidence * 100) })}
                </span>
              )}
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}

/** A test's result: whether it matches, what was captured, the response filled in and what stands under it. */
function Result({ result }: { readonly result: Tested }) {
  const channels = useChannels().data?.channels;
  const { roles } = useRoles();
  if (!result.matches) {
    return (
      <Badge variant="secondary" className="w-fit">
        {t("autoresp.noMatch")}
      </Badge>
    );
  }
  return (
    <>
      <Badge className="w-fit">{t("autoresp.matches")}</Badge>
      {result.captures.length > 0 && (
        <section aria-label={t("autoresp.captures")} className="flex flex-col gap-1.5">
          <h3 className="font-medium text-sm">{t("autoresp.captures")}</h3>
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
            {result.captures.map((c) => (
              <div key={c.keys.join()} className="contents">
                <dt className="font-mono text-muted-foreground">{captureKeys(c)}</dt>
                <dd className="min-w-0 whitespace-pre-wrap break-words font-mono">
                  {c.took ? (
                    c.value
                  ) : (
                    <span className="font-sans text-muted-foreground">{t("autoresp.unused")}</span>
                  )}
                </dd>
              </div>
            ))}
          </dl>
        </section>
      )}
      <section aria-label={t("autoresp.response")} className="flex flex-col gap-1.5">
        <h3 className="font-medium text-sm">{t("autoresp.response")}</h3>
        {result.response === "" && result.embed === null && (
          <p className="text-muted-foreground text-sm">{t("autoresp.empty")}</p>
        )}
        {result.response !== "" && (
          <pre className="whitespace-pre-wrap break-words rounded-md bg-muted p-3 font-mono text-sm">
            {result.response}
          </pre>
        )}
        {result.embed !== null && <EmbedPreview embed={result.embed} names={{ channels, roles }} />}
      </section>
      <Below label={t("autoresp.extension")} text={result.extension} />
      <Below label={t("autoresp.update")} text={result.update} />
    </>
  );
}

/** What stands under the response; nothing for "". */
function Below({ label, text }: { readonly label: string; readonly text: string }) {
  if (text === "") {
    return null;
  }
  return (
    <section aria-label={label} className="flex flex-col gap-1.5">
      <h3 className="font-medium text-sm">{label}</h3>
      <pre className="whitespace-pre-wrap break-words rounded-md bg-muted p-3 font-mono text-sm">
        {text}
      </pre>
    </section>
  );
}
