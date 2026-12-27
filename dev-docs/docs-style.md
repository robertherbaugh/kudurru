# Writing rules for the documentation

The pages of [docs.kudurru.io](https://docs.kudurru.io) use Simplified
Technical English (ASD-STE100). The rules apply to `docs/` and to the pages in
`docs-site/content` that are not generated. The site does not publish this page.

NOTE: The specification and the approved dictionary are the property of
ASD. Get them from [asd-ste100.org](https://www.asd-ste100.org/). This page
does not replace them. It lists the rules that this project applies.

## Check your text

Run the checks before you commit a change:

```sh
make docs-lint
```

The target runs two programs. CI runs them too.

| Program | What it checks |
|---|---|
| `hack/docs-lint.py` | The writing rules that a program can check, links, anchors and images |
| `hack/docs-commands.py` | Each `kudurru` and `kudurru-agent` command and flag, `make` target, Helm value, setting, object field, environment variable, API route and file path. It compares them with the generated references. |

Give a file or a directory to check less:

```sh
python3 hack/docs-lint.py docs/deploy/helm.md
python3 hack/docs-commands.py docs/deploy/helm.md
```

The programs do not compare words with the approved dictionary, and they do
not run the commands. A person must do both.

| Check | Limit |
|---|---|
| Sentence in a procedure step | 20 words at most |
| Sentence in other text | 25 words at most |
| Paragraph | 6 sentences at most |
| Page | 1,800 words at most, without code |
| Contractions (for example `don't`) | not allowed |
| Words that are not approved (for example `should`, `via`, `etc.`) | not allowed |
| Future tense (`will`) | not allowed |
| British spelling | not allowed |
| Numbers of the decision log (for example `D304`) | not allowed |
| Passive voice and `-ing` forms | listed when you use `--review` |

## Where a page belongs

`docs-site/data/nav.yaml` puts each page into one group of one tab. A page
that is not in this file stops the build.

| Type | It answers | Content |
|---|---|---|
| Walkthrough | "How do I start?" | One path from start to result, with screenshots |
| Guide | "How do I do this task?" | What you need, the steps, the check, the limits |
| Reference | "What is the value of this?" | Tables. Generated from the code when that is possible |
| How it works | "Why does it do this?" | The behavior and one diagram. No procedures |

- Write each fact on one page. Link to it from other pages.
- Do not write settings, flags or fields again that a generated reference
  has. Link to the reference and explain only the choice.
- Do not write about the implementation in a guide. Package names, tests,
  locks and internal types belong in `dev-docs/architecture/`.
- Do not write about the history of a feature. The changelog has it.
- Keep the URL and the heading anchors when you change a page. When you
  remove a page, add its URL to `docs-site/static/_redirects`.

## A guide page

1. Start with one or two sentences: what the reader can do with this page.
2. Give **Before you start** when the reader needs a role, a license or data.
3. Give the shortest correct path first. Put variants after it.
4. End a procedure with **Check the result**.
5. Put limits and rare cases in a table or a short list at the end.

Aim for 300 to 900 words. Split a page when it has two different tasks.
Put a screenshot beside the step that it explains.

## Rules

1. Write short sentences. Put one idea in each sentence.
2. Use the active voice. Write "The server sends the answer", not "The
   answer is sent".
3. Use the present tense. Do not use the future tense.
4. Use articles (`a`, `an`, `the`). Do not omit them.
5. Write one instruction in each step. Start the step with a verb.
6. Put a warning before the step that it applies to.
7. Use one word for one meaning. Use the same word every time. Use the
   [terms](#terms) below.
8. Use a simple word. Write "use", not "utilize". Write "start", not
   "initiate".
9. Do not use idioms, slang or jokes. Do not use `e.g.`, `i.e.` or `etc.`
   Write "for example" and "that is".
10. Do not use a contraction. Write "do not", not "don't".
11. Write numbers as digits. Put a space between the number and the unit
    (`30 seconds`).
12. Use a noun cluster of three words at most. Write "the list of block
    lists", not "the block list list view".

## Warnings and notes

Use these labels. Put them on their own line.

| Label | Use it when |
|---|---|
| `CAUTION:` | A mistake can cause a loss of data or a loss of service. |
| `NOTE:` | The text gives extra information. |

The documentation does not use `WARNING:`. In STE this label is only for a risk of
injury to people.

## Procedures

- Number the steps. Use one action in each step.
- Start each step with a verb in the imperative.
- Tell the reader what the result is after the last step, if the reader
  can see it.

### Verbs for the dashboard

| Verb | Use it for |
|---|---|
| Open | A page, a dialog or a file. |
| Click | A button, a link, a tab or a menu item. |
| Select | An option in a list, a radio button or a check box. |
| Enter | Text that the reader types in a field. |
| Turn on, turn off | A switch. |

## Show text from the screen

- Write the text of a button, field or page in **bold**: **New list**.
- Write a file name, a command, a key or a value that the reader types
  in `code`.
- Write a menu path with an arrow: **Filtering** > **Lists**.
- Use the exact words that the dashboard shows. If the dashboard shows
  `Allowlist`, write `Allowlist`.

## Screenshots

- Every screenshot has a figure caption and an alternative text.
- The captions start with `Figure N.` and say what the reader sees.
- The dashboard screenshots show demo data from the dashboard mock
  (`dashboard/src/mocks`). The names and numbers on your system are different.
- Do not edit a screenshot by hand. Take it again with
  `dashboard/scripts/guide-screenshots.mjs` (see [Take the screenshots
  again](#take-the-screenshots-again)).

### Take the screenshots again

1. Start the dashboard with the demo data:

   ```sh
   cd dashboard && bun run dev:mock -- --port 5199 --strictPort
   ```

2. Start a node for the block page screenshots. Use the helper in
   `dashboard/e2e/support/kudurru.ts`. Set `KUDURRU_GUIDE_BLOCKPAGE` to the block
   page address of the node.
3. Run the script from the `dashboard` directory:

   ```sh
   node scripts/guide-screenshots.mjs
   ```

The header of the script lists the environment variables. The script
writes the PNG files to `docs/guide/images/`.

## Terms

Use these terms. Do not use the synonyms in the right column.

| Term | Meaning | Do not use |
|---|---|---|
| dashboard | The web interface of kudurru. | UI, console, GUI |
| node | One running kudurru server. | instance, host (for the server) |
| client | A device that sends DNS queries. | machine, endpoint |
| client group | A set of clients. | group of devices |
| managed device | A laptop or a desktop that runs the kudurru agent and is in the list **Devices**. | endpoint, asset |
| agent | The program `kudurru-agent` on a managed device. | client (for the program) |
| link | The text that connects a laptop to a node one time. | token, invitation |
| query | A DNS question from a client. | request (for a DNS question) |
| request | A user asks an administrator to allow a name. | ticket |
| block list | A list of names that kudurru blocks. | blacklist, blocklist |
| allow list | A list of names that kudurru never blocks. | whitelist |
| policy | The rules that apply to a client group. | profile, rule set |
| zone | A part of the DNS name space that kudurru answers for. | domain (for a zone) |
| record | One DNS entry in a zone. | entry (for a DNS entry) |
| upstream | A DNS server that kudurru asks for an answer. | forwarder |
| administrator | A person who runs kudurru. | admin (except for the role and the account) |
| user | A person who uses the network. | end user |
| role | A set of permissions. | privilege level |

The names of dashboard pages, objects and settings are product names.
Keep them as they are: **Allowlist**, **Denylist**, `blocking.defaultResponse`.

## Walkthroughs

The First steps, laptop and DHCP sections are walkthroughs. Page weights in
`docs-site/hugo.yaml` set the order of their steps. The site adds the step
indicator and the Back and Next links.

To take only the DHCP screenshots again, use:

```sh
cd dashboard
KUDURRU_GUIDE_GROUPS=dhcp,dhcp-running node scripts/guide-screenshots.mjs
```

Use `dhcp-kubernetes,dhcp-kubernetes-running` for the Kubernetes DHCP captures.
Use `page-tour` for Domains, Denylist, License and the migration wizard.
Use `devices` for the pages about laptops with the agent.
