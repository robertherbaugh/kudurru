# For people on the network

Your network uses kudurru to find the addresses of websites.
This page helps you when a site is blocked, when your laptop has the kudurru agent, or when you have an account for the dashboard.
The administrator of your network decides which sites kudurru blocks.

## A site is blocked

Your browser can show the block page:

![The block page for the name ads.example.net. The page shows the reason, the list, the rule and a form with the title Request access.](images/block-page.png)

*Figure 1. The block page.*

| Item | Meaning |
|---|---|
| The name in the gray box | The name that kudurru blocked |
| **Reason**, **List**, **Rule** and **Policy** | Why kudurru blocked it |
| **Your device** | The address of your device |
| **Server** and **Time** | The node that answered, and the time |

The administrator can change the text and hide the reason.

## Ask for access

If the page has the form **Request access**, you can ask the administrator to allow the site.

1. Make sure that the name in the gray box is the site that you need.
2. Enter your name and how to reach you. These fields are optional.
3. Enter a reason of 500 characters at most in **Why do you need this site?**. The reason is optional.
4. Click **Request access**.

![The block page after the request. A message says that the request was sent to the administrator. The form stays on the page so that you can add details.](images/block-page-sent.png)

*Figure 2. The block page after you send a request.*

The administrator sees your text. They can also see the address of your device.
If you send the form again for the same name, kudurru updates your request.
A device can send 5 requests in 1 hour, unless the administrator changed this limit.

Open the site again to see the state of your request:

| State | What to do |
|---|---|
| Pending | Wait. You can add details in the form. |
| Approved | Open the site again. Your device can keep the old answer for approximately 10 minutes. |
| Denied | Read the note of the administrator. If you have a new reason, ask again. |
| Ended | The approval ended, or nobody decided in time. Ask again. |

## The block page does not show

| What you see | Cause | What to do |
|---|---|---|
| A certificate warning | The site uses HTTPS. The block page cannot have a valid certificate for it. | Do not install a certificate. Ask the administrator. |
| A browser error | Some sites permit only HTTPS with a valid certificate. | Ask the administrator if you need the site. |
| An error in an app | An app cannot show the block page. | Ask the administrator if you need the app. |
| The site opens on one device only | The browser or the device uses a different DNS server. | Ask the administrator which setting to use. |

## Your laptop has the kudurru agent

With the kudurru agent, a laptop uses the DNS server of your network everywhere, for example at home and in a hotel.
To see if the laptop is protected, open a terminal and run:

```sh
kudurru-agent status
```

| Task | What to do |
|---|---|
| Understand the first line | Read [What the colors mean](devices/status-colors.md). |
| Use the Wi-Fi of a hotel, or pause the agent | Read [Pause the agent and use sign-in pages](devices/pause-and-sign-in.md). |
| The agent does not work | Run `kudurru-agent doctor`. Give the last two lines to the administrator. |

### Add your laptop with a code

The administrator can ask you to add your laptop.

1. Install the agent and enter the link that the administrator gave you.
2. Open the address that the agent shows.
3. Sign in with your account.
4. Enter the code that the agent shows, and click **Continue**.
5. Compare the name of the computer with your laptop.
6. Click **Yes, add this computer**.

![The page Add this computer. It shows the name, the system and the address of the computer that waits, and the button Yes, add this computer.](images/device-activate.png)

*Figure 3. Add a computer only if you started this yourself.*

In most networks, an administrator must then approve the laptop. After that, the agent shows **Protected by**.
The page **Devices** of the dashboard shows your laptops.

## Use the dashboard

The administrator can give you an account.

1. Open the address that the administrator gave you, for example `https://dns.example.net:8080/`.
2. Enter your user name and password, or click the button of your company account.
3. Click **Sign in**.

If the browser shows a certificate warning, ask the administrator if this is normal.
To change your password or use an authenticator, read [Your account and tokens](dashboard/access.md).

Your [role](concepts.md#roles) decides which pages you can read and what you can change.
A page that you cannot read shows **Not permitted**. A button that you cannot use is gray.

![The Requests page for a viewer. A yellow message with the title Not permitted says that the role needs the permission unblockrequests.read.](images/viewer-not-permitted.png)

*Figure 4. A page that the role Viewer cannot read.*

The dashboard signs you out after a time that the administrator sets. The [default](dashboard/access.md#end-a-browser-session) is 30 minutes.

## Privacy

The query log can record the names that your device asks for.
It can also record the full address of your device, only its network, or neither.
If your laptop has the kudurru agent, the log can contain these names and addresses from each network that you use.
The command `kudurru-agent status` shows what the server records.

Ask the administrator what your network records and for how long.

## Get help

Send this information to the administrator of your network:

- the name in the gray box
- the time on the block page
- the address after **Your device**
