# Repair a reported problem

kudurru checks its own configuration and shows a message for each problem.

**Before you start:** The role Viewer can read the messages. To repair an object, you need a role that can change it.

## Repair a problem

1. Open **System** > **Diagnosis**, or click the message badge in the top bar.
2. Read the message and its hint.
3. Click the link to open the object.
4. Correct the cause.

![Diagnosis with an invalid entry error, an unreachable list warning and a policy priority notice.](../images/diagnosis.png)

*Figure 1. Each message has a level, a code and a link to the object.*

| Level | Meaning |
|---|---|
| **error** | Something does not work. Repair it now. |
| **warning** | Something works, but not as you want. |
| **info** | A notice. Read it. |

These codes are frequent:

| Code | Cause | Action |
|---|---|---|
| `InvalidEntries` | A list has a line that is not a valid entry | Open the list and correct the line |
| `ListUnreachable` | The last download of a list failed. kudurru uses the copy from before. | Check that the node can reach the URL. Then refresh the list. |
| `PriorityTie` | Two policies for the same clients have the same priority | Give one policy a higher priority |
| `UpdateAvailable` | A newer version of kudurru is available | Read the release notes, then [upgrade](../../deploy/upgrade.md) |

## Check the result

The message goes away after the next check.
If you do not find the cause, use [Troubleshooting](../troubleshooting.md).
