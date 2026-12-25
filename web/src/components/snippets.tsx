import { useState } from "react";
import { Button } from "../ui";

const LANGUAGES = ["Go", "Node", "Java", "OFREP"] as const;
type Language = (typeof LANGUAGES)[number];

/**
 * Code that evaluates a flag with an SDK key from TOGGLER_SDK_KEY, so the
 * key never has to be pasted into code. Go uses the Toggler provider; Node
 * and Java use OpenFeature's generic OFREP providers until Toggler's own
 * ship; OFREP is plain HTTP.
 */
export function snippet(language: Language, baseUrl: string, flag: string): string {
  switch (language) {
    case "Go":
      return `// go get github.com/biganashvili/toggler-go github.com/open-feature/go-sdk
provider, err := toggler.New(toggler.Options{
	BaseURL: "${baseUrl}",
	SDKKey:  os.Getenv("TOGGLER_SDK_KEY"),
})
if err != nil {
	log.Fatal(err)
}
// Don't wait for the provider: the app starts even if the server is away.
openfeature.SetProvider(provider)
client := openfeature.NewDefaultClient()
enabled := client.Boolean(ctx, "${flag}", false, openfeature.EvaluationContext{})`;
    case "Node":
      return `// npm install @openfeature/server-sdk @openfeature/ofrep-provider
import { OpenFeature } from "@openfeature/server-sdk";
import { OFREPProvider } from "@openfeature/ofrep-provider";

OpenFeature.setProvider(
  new OFREPProvider({
    baseUrl: "${baseUrl}",
    headers: [["Authorization", \`Bearer \${process.env.TOGGLER_SDK_KEY}\`]],
  }),
);
const client = OpenFeature.getClient();
const enabled = await client.getBooleanValue("${flag}", false);`;
    case "Java":
      return `// Maven: dev.openfeature:sdk and dev.openfeature.contrib.providers:ofrep:0.0.2
OfrepProviderOptions options = OfrepProviderOptions.builder()
    .baseUrl("${baseUrl}")
    .headers(ImmutableMap.of("Authorization", "Bearer " + System.getenv("TOGGLER_SDK_KEY")))
    .build();
OpenFeatureAPI api = OpenFeatureAPI.getInstance();
api.setProvider(OfrepProvider.constructProvider(options));
boolean enabled = api.getClient().getBooleanValue("${flag}", false);`;
    case "OFREP":
      return `# Any OpenFeature remote evaluation (OFREP) client works; or call it directly:
curl -X POST "${baseUrl}/ofrep/v1/evaluate/flags/${flag}" \\
  -H "Authorization: Bearer $TOGGLER_SDK_KEY" \\
  -H "Content-Type: application/json" -d '{"context":{}}'`;
  }
}

/** Snippets for each language, one shown at a time. */
export function Snippets({ baseUrl, flag = "new-checkout" }: { baseUrl: string; flag?: string }) {
  const [language, setLanguage] = useState<Language>("Go");
  return (
    <div className="grid gap-3">
      <div role="tablist" aria-label="Language" className="flex w-fit gap-1 rounded-lg bg-muted p-1">
        {LANGUAGES.map((l) => (
          <button
            key={l}
            type="button"
            role="tab"
            aria-selected={l === language}
            onClick={() => setLanguage(l)}
            className="cursor-pointer rounded-md px-3 py-1 font-medium text-muted-foreground hover:text-title aria-selected:bg-card aria-selected:text-title aria-selected:shadow-xs"
          >
            {l}
          </button>
        ))}
      </div>
      <pre role="tabpanel" aria-label={`${language} snippet`} className="overflow-x-auto rounded-lg border border-border bg-muted p-4 text-xs leading-5 text-title">
        <code>{snippet(language, baseUrl, flag)}</code>
      </pre>
      <CopyButton text={snippet(language, baseUrl, flag)} label="Copy snippet" />
    </div>
  );
}

/** Copies text to the clipboard, and says so. */
export function CopyButton({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState<boolean>();
  return (
    <span className="inline-flex flex-wrap items-center gap-3">
      <Button
        onClick={() =>
          navigator.clipboard?.writeText(text).then(
            () => setCopied(true),
            () => setCopied(false),
          ) ?? setCopied(false)
        }
      >
        {label}
      </Button>
      {copied === true && <span role="status">Copied.</span>}
      {copied === false && <span role="status">Can't reach the clipboard here: select the text and copy it.</span>}
    </span>
  );
}
