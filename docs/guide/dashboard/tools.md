# Test DNS and run checks

See what kudurru does with a name for one client, remove an answer from the cache and check the node.

**Before you start:** The role Viewer can use the query tool and the checks. To flush the cache, you need Operator or Admin.

## Test a name

1. Open **System** > **Tools**.
2. Enter the name in **Name** in the section **Query (dig)**.
3. Select the **Type**, for example `A`.
4. Enter the address of the client in **As client**.
5. Click **Query**.

![Tools with a completed Query (dig) result and its answer records.](../images/tools-query.png)

*Figure 1. The result shows the status, the answer and the upstream.*

kudurru uses the groups and policies of the address in **As client**.
If a list blocked the name, the result shows **Matched list** and **Rule**.

The tool does not use the network. It cannot show that a client can reach port 53.
To test that, run `nslookup example.com` on the client.

On the command line, use:

```sh
kudurru query ads.example.net --client 192.168.1.23
```

## Remove an answer from the cache

1. Enter the name in the section **Response cache**.
2. Click **Flush name**.

If you leave the field empty, the button is **Flush all** and removes all answers.
**Flush name** does not remove the names below it.
In a cluster, this clears only the node that serves your dashboard. The client also has its own cache.

## Run the checks

1. Click **Run checks** in the section **Doctor**.
2. Read the lines with `[warn]` or `[FAIL]`.
3. Correct the problem and click **Run again**.

![The tools Response cache and Doctor, and the section Import objects. The Doctor shows the message Some checks failed and a list of checks.](../images/tools-doctor.png)

*Figure 2. The result of the checks.*

On the host, `kudurru doctor` also checks the ports, the file permissions and the data directory.

## Import and export objects

**Import objects** creates or changes objects from YAML or JSON, the same as `kudurru apply`.
kudurru refuses an object that a file, Kubernetes or an integration owns.

**Backup and export** downloads the objects as JSON files and each zone as a BIND file.
These files are not a full backup. Use [Back up](../maintenance.md#back-up) for that.

To move from Pi-hole or Technitium, read [Import from another DNS server](import.md).
