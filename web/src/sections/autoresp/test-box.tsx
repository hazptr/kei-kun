import { useMutation } from "@tanstack/react-query";
import { type FormEvent, useId, useState } from "react";
import { MaxSample, type RuleInput, type Test, type Tested } from "@/api/gen/autoresp";
import { useApi } from "@/app/api";
import { t } from "@/app/strings";
import { type FieldErrors, fieldErrors } from "@/components/field-errors";
import { Counter, Labelled, Problem } from "@/components/form";
import { describedBy } from "@/components/problem-text";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { captureKeys, chars, testPath } from "./model";

/**
 * The Test box: a sample message checked against the unsaved rule by the bot's own matcher (POST
 * /test). The result goes as soon as anything it came from changes. What the server refuses in the
 * rule goes to `onRefused`, for the rule's fields.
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
  const body: Test = {
    matchType: rule.matchType,
    pattern: rule.pattern,
    ignoreCase: rule.ignoreCase,
    response: rule.response,
    message,
  };
  const isCurrent = (tested: Test | undefined) => JSON.stringify(tested) === JSON.stringify(body);
  const test = useMutation({
    mutationFn: (sent: Test) => api.send<Tested>("POST", testPath, sent),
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
    test.mutate(body);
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
          aria-invalid={n > MaxSample || refused.message !== undefined}
          aria-describedby={describedBy(
            `${id}-aside`,
            refused.message !== undefined && `${id}-problem`,
          )}
          onChange={(e) => setMessage(e.target.value)}
        />
      </Labelled>
      <div className="flex justify-end">
        <Button
          type="submit"
          variant="outline"
          size="sm"
          disabled={rule.pattern.trim() === "" || n > MaxSample || test.isPending}
        >
          {t("autoresp.test")}
        </Button>
      </div>
      <div aria-live="polite" className="flex flex-col gap-4 empty:hidden">
        {current && test.isError && <Problem error={test.error} />}
        {current && test.isSuccess && <Result result={test.data} />}
      </div>
    </form>
  );
}

/** A test's result: whether it matches, what was captured, the response filled in. */
function Result({ result }: { readonly result: Tested }) {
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
        {result.response === "" ? (
          <p className="text-muted-foreground text-sm">{t("autoresp.empty")}</p>
        ) : (
          <pre className="whitespace-pre-wrap break-words rounded-md bg-muted p-3 font-mono text-sm">
            {result.response}
          </pre>
        )}
      </section>
    </>
  );
}
