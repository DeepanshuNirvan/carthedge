#!/bin/sh
# Nightly Postgres dump to S3. Cron (as ubuntu):
#   30 2 * * * /home/ubuntu/carthedge/deploy/backup.sh >> /home/ubuntu/backup.log 2>&1
# Old dumps are deleted by an S3 lifecycle rule (expire after 14 days), not here.
set -eu
cd "$(dirname "$0")"
. ./.env
FILE="carthedge-$(date +%Y%m%d-%H%M).sql.gz"
# pg_dump compresses the dump itself: through a pipe to gzip, a failed dump still
# exits 0 and an empty file replaces the backup
docker compose -f docker-compose.prod.yml exec -T postgres pg_dump -U carthedge -Z 6 carthedge > "/tmp/$FILE"
aws s3 cp "/tmp/$FILE" "s3://$BACKUP_BUCKET/db/$FILE" --region "$S3_REGION"
rm "/tmp/$FILE"
echo "$(date) backed up $FILE"
