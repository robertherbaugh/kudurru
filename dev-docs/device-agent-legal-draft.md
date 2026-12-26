# Device agent: draft terms for counsel

**DRAFT for review by counsel. Not in force. Not legal advice. Nothing here
changes any license or agreement.**

This page collects what the license texts would need so that managed devices can
be sold and the kudurru agent can be given to end users. It is a list of facts,
wording to start from and open questions. The texts in force stay as they are:
the [Kudurru Community License](../LICENSE), the
[enterprise notice](../ee/LICENSE.md) and the
[Commercial Software License Agreement](../COMMERCIAL_LICENSE_AGREEMENT.md) ("the
Agreement" below). Section numbers refer to version 1.0 of October 12, 2026.

No fee is proposed here. The technical design is
[device-agent.md](device-agent.md), and its section numbers are marked "design".

Until counsel has approved terms and they are published, the license portal does
not send an Order Form with managed devices (`DEVICE_TERMS_URL` in
`license-server/shared/catalog.ts`).

## 1. Facts for counsel

What the agent is: a program for Linux, Windows and macOS laptops and desktops.
It directs the DNS queries of the machine to the kudurru server that the
operator of that server runs.

What it does on the machine:

- It runs as a system service with administrative rights, and shows a status
  icon.
- It changes the DNS configuration of the operating system, repairs the change
  when another program undoes it, and restores the earlier settings when it is
  removed.
- It sends the DNS queries that use the system's resolver to the operator's
  server, encrypted, on every network. Exceptions go to the DNS of the current
  network or VPN: names that belong to a VPN or a private network, names on a
  network that the operator trusts, and names during the sign-in to a public
  Wi-Fi.
- While the server cannot be reached, a group that allows it uses the DNS of the
  current network, unfiltered and with a visible warning ("fail open").
- In strict mode, which the operator chooses per group, it blocks other plain
  DNS and DNS over TLS that leaves the machine.
- In a group that refuses unfiltered DNS ("fail closed"), the machine can
  resolve no names while the server cannot be reached.
- In a protected group it asks for a code before it is paused or removed. An
  administrator of the machine can still remove it.
- It reports to the operator's server its version, the version of the operating
  system, its protection state with times and reasons, and signs that it was
  stopped or changed (design 5.9.4). At enrollment it sends the host name, the
  platform and a one-way digest of the machine's identifier (design 5.9.2).

What it does not do:

- It has no contact with the licensor: no telemetry, no crash report, no license
  check and no update check (design 1 and 15.5). Besides the operator's server
  and the DNS of the current network it contacts one connectivity-check address
  of the operating system's vendor (design 11.6).
- It does not read or send the content of traffic, web pages, files or messages.
- It runs nothing that the server sends. The server can choose settings from
  closed lists only (design 5.9.3).

Who acts:

- The operator of the server installs the agent, or has it installed through a
  device management service, or sends a link to the person at the machine, who
  installs it.
- The operator receives the data. The licensor does not.

Whether the program is installed on a machine that the operator does not own is
the operator's choice. The software cannot tell.

## 2. Definitions

The Agreement (Section 2) and the Community License (Section 6) define neither an
agent nor a device. Wording to start from:

> **Agent** means the Kudurru endpoint program, in object code, that directs a
> machine's DNS queries to a Kudurru server.
>
> **Device** means one physical or virtual end-user machine that holds a
> credential issued by Customer's Kudurru server and has not been revoked. A
> disabled Device is a Device.
>
> **Licensed Devices** means the highest number of Devices enrolled at one time
> that the Order Form states.

How the software counts, so that text and software agree (design 10.2):

- Active and disabled devices count. A disabled device counts because disabling
  would otherwise be a way to swap places.
- A machine that waits for approval and an unused enrollment link do not count.
- One laptop with two users is one device. One laptop enrolled at two servers is
  one device at each.
- A machine without the agent that uses a DNS profile issued by the server for
  that one machine (design DA9) holds a credential and counts.

Questions: Does "credential" cover the profile case clearly enough? Is a virtual
desktop that is created anew every day one device or many?

## 3. A device is not a node

"A replica capable of actively serving or managing DNS is a Node" (Agreement,
Section 2) could be argued to include the agent, because the agent runs a DNS
listener for its own machine. Add to the definition of Node:

> An Agent, including the local DNS listener it runs, is not a Node.

The same sentence for the definition of "Node" in Section 6 of the Community
License.

## 4. Software

The Agreement defines Software as the "DNS server, API, management plane, and
associated Kudurru code identified on an Order Form". Add the Agent by name.

The agent's source is in `ee/agent/` and the server's part in `ee/devices/`, so
both are Enterprise Materials. The agent's binary also contains a few packages of
the core from `internal/`, which are Software and not Enterprise Materials.
Wording to start from:

> The Software includes the Agent. The source code of the Agent under `ee/` is
> Enterprise Materials.

Question: must an Order Form for Commercial Core with a named devices module say
more than the module's name (Sections 3.2 and 4.1)?

## 5. Distribution to end users

Section 3.5 allows copies to Authorized Users only, "solely to perform permitted
operations" and under written confidentiality obligations. Section 6.2(a)
forbids distribution. An agent that staff, students or guests install does not fit
either. Draft for a new Section 3.8:

> Customer may reproduce the unmodified Agent in object code and distribute it,
> directly or through a device management service, to machines of its personnel,
> students, members and guests, up to the number of Licensed Devices, solely to
> use Customer's Kudurru servers.

Section 6.2(a) then needs "except as Section 3.8 permits", and the
confidentiality obligation of Section 3.5 needs an exception for the unmodified
Agent.

Questions:

- Machines that the person owns: is the same grant enough?
- Contractors who bring their own machine and work for several customers.
- May a customer sign, repackage or rename the installer? Repackaging for a
  device management service is common.
- May a customer distribute a modified agent, which Section 3.4 lets it make for
  internal use?
- A copy that stays on a machine after the person has left the customer.

## 6. Service providers

Section 4.4 requires an Order Form to say whether nodes are pooled or separate
per client. For devices the Order Form needs the same, and in addition:

- the provider's right to install the agent on machines of its clients;
- who accepts the end-user terms: the provider, the client or the person;
- whether the agent and its pages may carry another name;
- who removes the agent when a client leaves, and until when.

Wording to start from:

> If Service Provider Use is authorized, the Order Form states whether Licensed
> Devices are a pooled aggregate across clients or separate allocations per
> client, and names the clients on whose machines Customer may install the Agent.

## 7. Counting, records and overage

Sections 10.1 to 10.3 speak of nodes only. Section 6.2(c) forbids using "more
Nodes or higher-tier features than purchased". Draft:

- 6.2(c): "use more Nodes, more Devices or higher-tier features than purchased".
- 10.1: records of "purchased and deployed Production Node quantities and the
  highest number of Devices enrolled at one time".
- 10.2: self-certification of "Node and Device usage". The server shows the
  number, so no scan of machines is needed.
- 10.3: the threshold of 10% applies to Nodes and to Devices, each by itself.

State the behavior of the software, and that it is no waiver (compare Sections 4.6
and 4.7):

> The Software does not stop the DNS of a Device and does not remove a Device
> because the number of Licensed Devices is exceeded or a key has expired. It
> refuses to enroll further Devices. Neither behavior extends the number of
> Licensed Devices or the Subscription Term.

Facts: on Kubernetes two server replicas can accept one device each at the same
moment, so a customer can be one over by accident. A lower number at renewal does
not remove enrolled devices.

## 8. Fees

Section 5.1 names subscription fees, Node fees, additional feature fees and
support charges. Add "Device fees" next to Node fees. Section 5.2 allows prorated
charges for changes to "Node quantities or plan level". Add the number of
Licensed Devices.

The portal already treats the fee as an amount per device and year that a license
admin types into the Order Form. It has no default and no list price, and the
public pages say "quoted". This draft names no amount.

Questions: does an increase during the term need an amendment each time, or can an
Order Form agree a rate for later additions? Can the number go down before the
renewal?

## 9. End of the agreement

Section 13.3 requires the customer to uninstall or disable unlicensed deployments
within 30 days. For a fleet of laptops:

- Who removes the agent from the machines, and what happens with those that are
  not seen within 30 days?
- The server can revoke devices, many in one step. An agent whose device is
  revoked gives the DNS settings of the machine back after a few minutes, when it
  can reach the server, and deletes its credential after 30 days (design 5.8). The
  program itself stays installed: the server has no way to remove it, by design.
- If the customer only turns the server off, the agent does not learn that the
  agreement ended. An open group then uses the DNS of the network without
  filtering. A closed group resolves no names until somebody acts at the machine.
  The text should oblige the customer to revoke the devices first.

Section 13.4 (no intentional stop of DNS) and Section 5.4 should cover devices:

> Licensor will not use key revocation or expiry to stop the DNS of a Device.

## 10. Community License

The table in Section 6 has no row for managed devices. Draft:

| Capability | No key | Free Personal/Nonprofit Key | Business Key |
|---|---|---|---|
| Managed devices enrolled with the Kudurru agent (`ee/devices`, `ee/agent`) | No | Up to 100 | As specified in commercial agreement |

Every personal key covers 100 devices, including the keys issued before the
feature existed.

Section 2.1 covers a home server for private use and says that "incidental DNS
queries from a work device" do not make it commercial. An always-on agent on a
laptop that belongs to an employer goes beyond "incidental". Decide between:

- allowed when the individual chose to install it on a machine he or she may
  configure, for private use of the household's server; or
- not allowed.

The first is easier to explain. The second is safer against a business that
runs its fleet on private keys. Either way the text should say it.

Other questions:

- Does a changed table require version 1.1, and what applies to copies released
  under 1.0? Section 4 grants the license "for copies released under this version".
- May a member of the household or of a nonprofit receive the agent without a
  copy of the license text (Section 5, item 2)? If not, the installers have to
  include it.
- "A free key does not authorize more than three Kudurru Nodes": add the
  sentence for 100 devices.
- A nonprofit with more than 100 laptops: a commercial agreement, or an exception
  in writing as for nodes?

## 11. End-user terms

One page for the person at the machine, shown by the installers. To say, in plain
words:

- permission to use the unmodified agent with a server that the person is
  authorized to use;
- no warranty, and the limits of what a DNS agent can do (design 3.2);
- the operator of that server decides the policy and can see the queries;
- how to pause and remove the agent, and that a protected group asks for a code;
- the open source notices of the parts from others.

Questions:

- Is acceptance needed, or is notice enough?
- How does a silent installation by an employer bind the employer, and what must
  the employer tell the person?
- Minors: a parent installs the agent on a child's laptop.
- If the terms must be readable later on the machine, the agent needs a place
  that shows them. The design has none yet. A command such as
  `kudurru-agent license` and an entry in the menu of the icon are the options.

## 12. Privacy notice

For the person at the machine. To say:

- **What the operator's server receives:** the time, name and type of each DNS
  query that goes through the agent, the network address the machine connects
  from, the name of the device, the versions of the operating system and the
  agent, and the state reports of point 1.
- **What it stores:** that depends on the operator's settings. The query log can
  be off, or leave out names or clients. The agent shows the mode in use under
  "What your server records" (design 2.3).
- **Who controls it:** the operator of the server.
- **What the licensor receives:** nothing.
- **How long** the operator keeps it, and whom to ask.
- **How to see and remove** the agent.

For the operator: a template notice to staff, students or members, with the same
points and the operator's own retention period.

To check, because an employer who sees the DNS queries of staff may be
monitoring them:

- laws on notice of electronic monitoring at work, for example New York Civil
  Rights Law section 52-c, and similar laws of other states;
- notice, legal basis and works council duties in the European Union and in the
  United Kingdom;
- an agent that also runs in the private time of the person, or on a private
  machine;
- devices of children at home and in schools;
- whether the licensor needs a data-processing agreement at all when it receives
  nothing, except in a support case where a customer sends logs.

## 13. Publisher and licensor

The licensor in the Agreement, in the Community License and in `NOTICE` is Robert
Herbaugh. The portal prints the same name on Order Forms (`LICENSOR_NAME`), and
the grant in [CONTRIBUTING.md](../CONTRIBUTING.md) is made to "Robert Herbaugh, the
project owner". The signed installers are to name **Kudurru Security, LLC** (United
States) as publisher.

Counsel should supply:

- an assignment or an exclusive license of the copyrights and the marks to the
  company, or a written license to publish and sign the agent;
- whether the contributors' grant, made to a named person, can pass to the
  company, and what has to be asked of contributors if it cannot;
- the assignment of existing agreements under Section 15.4, which needs the other
  party's consent except in a merger or a sale of substantially all assets;
- new party names in all texts from one stated date.

Until then the installers may name the company as publisher only if it holds a
written license to publish. The build signs nothing until the repository variable
`AGENT_SIGNING_ENABLED` is set (design 15.3), so that is the switch to hold back.

## 14. Distribution of cryptography

The agent contains TLS and is published for download worldwide. Is an export
classification, a notification or a report needed in the United States for a
published program whose source is available but not under an open-source license?
Does the answer differ from the server, which has used TLS from the start? The
app stores and signing services may ask the same question.

## 15. Checklist to put it in force

1. Counsel approves the final texts: the changes to the Agreement and the
   Community License, the end-user terms and the privacy notice.
2. The changed texts get new version numbers and dates. Decide what applies to
   agreements that are already accepted.
3. The Device Terms are published under `docs.kudurru.io/project/`.
4. `DEVICE_TERMS_URL` in `license-server/shared/catalog.ts` is set to that page.
   This is the switch that lets the portal send an Order Form with devices.
5. Schedule A gets the rows "Licensed Devices" and the device fee. The portal
   already prints them on a form with devices, as "Licensed Devices" and "Annual
   fees / Node fees / Device fees", so the wording should match.
6. If the licensor changes: `LICENSOR_NAME`, `NOTICE`, the grant in
   CONTRIBUTING.md, the three license texts and the metadata of the packages
   change together.
7. The installers show the end-user terms, and the agent shows them later if
   counsel asks for it (point 11).
8. `LICENSING.md`, the [enterprise page](../docs/enterprise.md) and the website are
   checked against the final wording, in particular "What counts as a managed
   device".
