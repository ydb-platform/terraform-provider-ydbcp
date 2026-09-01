resource "ydbcp_backup_schedule" "daily" {
  container_id      = "your-project-id"
  database_name     = "/your-cluster/your-database"
  database_endpoint = "grpcs://ydb.example.com:2135"

  name    = "daily-backup"
  crontab = "0 3 * * *" # every day at 03:00 (server-local time)

  ttl                      = "720h" # keep backups for 30 days
  recovery_point_objective = "25h"
}
