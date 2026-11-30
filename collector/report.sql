
.headers on
.mode column
.nullvalue NULL

.print '=== TOTAL ANNOUNCEMENTS BY EXCHANGE ==='
SELECT source,
       COUNT(*) AS total,
       SUM(backlog) AS backlog_rows
FROM announcements
GROUP BY source;

.print '=== DETECTION LATENCY: MEDIAN AND P95 ==='
WITH lags AS (
    SELECT source,
           (first_seen_ms - disseminated_ms) / 1000.0 AS lag_seconds
    FROM announcements
    WHERE backlog = 0
),
ranked AS (
    SELECT source, lag_seconds,
           ROW_NUMBER() OVER (
               PARTITION BY source ORDER BY lag_seconds
           ) AS rn,
           COUNT(*) OVER (
               PARTITION BY source
           ) AS cnt
    FROM lags
)
SELECT source,
       COUNT(*) AS samples,
       ROUND(AVG(CASE WHEN rn = (cnt + 1) / 2
                      THEN lag_seconds END), 2) AS median_seconds,
       ROUND(MAX(CASE WHEN rn = CAST(cnt * 0.95 AS INTEGER)
                      THEN lag_seconds END), 2) AS approximate_p95_seconds
FROM ranked
GROUP BY source;

.print '=== TOP CATEGORIES / SUBCATEGORIES ==='
SELECT source, category, subcategory, COUNT(*) AS total
FROM announcements
GROUP BY source, category, subcategory
ORDER BY total DESC
LIMIT 30;

.print '=== ANNOUNCEMENTS BY HOUR (IST) ==='
SELECT source,
       strftime(
           '%H',
           datetime(disseminated_ms / 1000, 'unixepoch', '+5 hours', '+30 minutes')
       ) AS hour_ist,
       COUNT(*) AS total
FROM announcements
GROUP BY source, hour_ist
ORDER BY hour_ist;

