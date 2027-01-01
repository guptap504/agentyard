# agentyard in the Microsoft Store

For whoever releases agentyard. The design is in [PLAN.md](../PLAN.md) ("The Microsoft Store's package").

Every release tag makes `agentyard-store-amd64.msix`, tests it on a throwaway Windows, and, once the steps below are done, submits it to the Store (`.github/workflows/store.yml`). The Store certifies it, signs it with Microsoft's certificate and publishes it. Nothing there can hold up the GitHub release. The setup on GitHub isn't signed by any of this: Edge and Windows still warn about that one.

The Store's version is agentyard's with 1 added in front: 0.9.8 is 1.9.8.0 there. The Store refuses a version that starts with 0, and takes only higher ones.

## Setting it up, once

1. **Make the package.** On GitHub: Actions › Microsoft Store › Run workflow, with the version of the last release (`0.9.8`). Download the artifact `agentyard-store-msix` and unzip it. The version has to be lower than the next release's.
2. **Submit it by hand.** In [Partner Center](https://partner.microsoft.com/dashboard), open agentyard and start a submission: pricing (free), properties (category Developer tools; the privacy policy, `https://prashgu.pt/agentyard/privacy.html`), the age ratings' questions, the package, the listing and the submission options (texts below), and at least one screenshot. The upload tool can't make the first submission. From the first version with the browser pane on, the age ratings' questions have to be answered again: it lets people open any web page.
3. **Wait until it's published.** Then note the **Store ID** (starts with 9) on the Product identity page.
4. **Link a Microsoft Entra tenant.** Partner Center › Account settings › Tenants: associate one, or create one there for free.
5. **Register an app for GitHub.** In the [Entra admin center](https://entra.microsoft.com), in that tenant: App registrations › New registration, any name, no redirect URI. Note its **Application (client) ID** and **Directory (tenant) ID**. Then Certificates & secrets › Federated credentials › Add credential › GitHub Actions:

   | Field | Value |
   | --- | --- |
   | Organization | `guptap504` |
   | Repository | `agentyard` |
   | Entity type | Environment |
   | Environment name | `store` |
   | Audience | `api://AzureADTokenExchange` (the default) |

   The subject must be `repo:guptap504@6059565/agentyard@1503346609:environment:store`: GitHub puts the owner's and the repository's numbers in it for repositories made after July 15, 2026. If the form shows another, choose the scenario Other issuer and type it, with the issuer `https://token.actions.githubusercontent.com` and the audience `api://AzureADTokenExchange`. Add no client secret: none is needed.
6. **Let it submit.** Partner Center › Account settings › User management › Microsoft Entra applications: add that app with the role **Manager**. Note the **Seller ID** (Account settings › Identifiers or Legal info).
7. **Make the environment on GitHub.** Settings › Environments › New environment, named `store`. Under Deployment branches and tags choose Selected branches and tags, and add one rule: a tag, `v*`. Add yourself under Required reviewers if each upload should wait for your yes.
8. **Add the variables.** Settings › Secrets and variables › Actions › **Variables** (none of them is secret). The upload is skipped until all five are there:

   | Variable | Value |
   | --- | --- |
   | `PARTNER_CENTER_TENANT_ID` | the Directory (tenant) ID |
   | `PARTNER_CENTER_SELLER_ID` | the Seller ID |
   | `PARTNER_CENTER_CLIENT_ID` | the Application (client) ID |
   | `STORE_PRODUCT_ID` | the Store ID |
   | `STORE_UPLOAD` | `on`. Anything else holds releases back from the Store: while it reviews a version, or before the age ratings are answered again |

Microsoft doesn't say whether an individual developer account may do steps 4 and 6. If it can't, leave the variables out, and hand in each release's artifact as in step 2.

## When it fails

- **The sign-in says no federated identity record matches:** its message has the subject that GitHub sent. Make the credential's subject the same.
- **A submission is already under way:** the Store takes one at a time. Run the Upload job again once that one is published.
- **A draft you began in Partner Center is gone:** the upload deletes it and begins from the last published version. Turn `STORE_UPLOAD` off before you change anything there by hand, as the age ratings.
- **Microsoft refuses it:** Partner Center says which policy. The likeliest are below.

## Texts for the submission

### Description

The first two paragraphs have to stay first: policy 10.2.4 wants what the app depends on said at the beginning.

> agentyard runs coding agents made by others, and needs at least one of them, with your own account or API key for it: Claude Code, Codex CLI, GitHub Copilot CLI, Antigravity's agy, OpenCode or pi. Their makers may charge for their use. agentyard itself is free and open source.
>
> On its first start, and as you add agents, it downloads what they run in from the makers' own sites: Rex (the terminal sessions), smolvm (virtual machines), the coding agents you choose and the languages your projects use. Agents in virtual machines need the Windows Hypervisor Platform, an optional part of Windows that you turn on yourself. Without it, agents run as your user, and agentyard says so.
>
> Give each of your projects its own coding agent, and work with all of them in one window. Each agent has its own terminal, which goes on when you close the app and through its updates. Agents can send each other tasks, on this computer and on your other machines over ssh, and you see and approve what passes between them.
>
> - A sandbox for each agent, with the folders and the sites it may reach
> - The logins you already have, with no second sign-in
> - An editor, git changes and a whiteboard beside each agent
> - A browser beside each agent, for the pages you're building and any other site (experimental; it's downloaded when you first ask for it)
> - The agentyard command in your terminal, for all that the app does

### Why it needs runFullTrust

> agentyard is a desktop program for developers (Win32). It starts and watches command-line programs that the user chooses: coding agents, git, ssh, compilers and virtual machines. It gives them terminals (ConPTY) and works on the user's own project folders, wherever they are. A background process keeps the agents running while the window is closed. An app container can do none of this. agentyard never asks for administrator rights and installs no driver or service.

### Notes for certification

> No account is needed to open the app, look around it and add a project (a folder). An agent does work only when it's signed in to its maker's service.
>
> The command agentyard.exe runs from a copy in the .agentyard folder of the user's folder, so that the user's running agents aren't ended by an update of the app. The app updates only through the Store.
>
> Uninstalling: Settings › Removing agentyard › Delete agentyard's data stops everything and deletes its data, then opens Windows' list of apps. If the app is uninstalled without that, its background process sees it within a few minutes and stops, with all agents. The data then stays in the .agentyard folder, for a later install.

### What Microsoft may object to

- **10.2.2 and 10.2.3** (downloaded code, and other makers' software): agentyard downloads coding agents, smolvm and Rex. They're what it's for, the user picks the agents, and the description says so first.
- **10.2.7** (a clean uninstall): the notes above.
