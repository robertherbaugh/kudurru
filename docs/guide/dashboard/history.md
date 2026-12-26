# Compare activity over time

The **Long-term** page shows statistics for weeks, months or a year. Use it to
compare two periods or to find a peak.

**Before you start:** You need the `viewer` role or a higher role, and a
[license key](license.md). Without a key, kudurru collects the
statistics but shows only the last 24 hours, on the [Dashboard](activity.md).

## Select a period

1. Open **Overview** > **Long-term**.
2. Select **All nodes** or one node in **Node scope**.
3. Select **7 days**, **30 days**, **90 days** or **1 year**.
4. For a different period, set **From** and **To**.
5. Read the totals and the chart.
6. Click a bar to open the query log for that time.

![The Long-term page with a selected period, totals, a time chart and top domain tables.](../images/long-term.png)

*Figure 1. Each bar contains the queries of one time interval.*

Below the chart, tables show the top domains, clients, upstreams, lists and local zones.
The label **approximate** marks numbers that are estimates.

## What limits the data

- kudurru keeps totals for each minute for 35 days, for each hour for 400 days, and for each day without a limit.
- kudurru deletes the queries themselves after 30 days by default. A bar for an older time opens an empty query log.
- [Settings of the query log](query-log.md#record-less) can hide clients and names in the tables.

## Check the result

Select a different period. The totals and the chart change.
An empty chart means that the nodes have no statistics for that period.
