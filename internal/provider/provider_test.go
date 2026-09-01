package provider

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ydb-platform/terraform-provider-ydbcp/internal/client"
	pb "github.com/ydb-platform/ydbcp/pkg/proto/ydbcp/v1alpha1"
)

// Acceptance tests run against a live ydbcp (see docker-compose.yaml in the
// ydbcp repo, which starts ydbcp with dummy auth plus a local YDB):
//
//	TF_ACC=1 YDBCP_ENDPOINT=localhost:50051 YDBCP_TEST_DATABASE=/local \
//	  YDBCP_TEST_DATABASE_ENDPOINT=grpcs://local-ydb:2135 go test ./internal/provider/ -v
var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"ydbcp": providerserver.NewProtocol6WithError(New("test")()),
}

func testAccPreCheck(t *testing.T) {
	if os.Getenv("YDBCP_ENDPOINT") == "" {
		t.Fatal("YDBCP_ENDPOINT must be set for acceptance tests")
	}
}

func testAccClient(t *testing.T) *client.Client {
	c, err := client.New(context.Background(), client.Config{
		Endpoint: os.Getenv("YDBCP_ENDPOINT"),
		Insecure: true,
	})
	if err != nil {
		t.Fatalf("creating ydbcp client: %v", err)
	}
	return c
}

// testAccCheckScheduleDestroyed verifies the soft delete happened: the
// schedule row survives, but its status must be DELETED.
func testAccCheckScheduleDestroyed(t *testing.T) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		c := testAccClient(t)
		defer c.Close()
		for name, rs := range s.RootModule().Resources {
			if rs.Type != "ydbcp_backup_schedule" {
				continue
			}
			schedule, err := c.BackupSchedule.GetBackupSchedule(context.Background(),
				&pb.GetBackupScheduleRequest{Id: rs.Primary.ID})
			if status.Code(err) == codes.NotFound {
				continue
			}
			if err != nil {
				return fmt.Errorf("reading %s after destroy: %w", name, err)
			}
			if schedule.GetStatus() != pb.BackupSchedule_DELETED {
				return fmt.Errorf("%s (%s) still exists with status %s", name, rs.Primary.ID, schedule.GetStatus())
			}
		}
		return nil
	}
}

// A fresh container id per run: ydbcp deletes schedules softly and the
// deleted ones still count against the per-database schedule quota, so
// reusing a container across runs would exhaust it.
func testAccScheduleConfig(containerID, name, crontab string, extra string) string {
	database := os.Getenv("YDBCP_TEST_DATABASE")
	endpoint := os.Getenv("YDBCP_TEST_DATABASE_ENDPOINT")
	return `
provider "ydbcp" {
  insecure = true
}

resource "ydbcp_backup_schedule" "test" {
  container_id      = "` + containerID + `"
  database_name     = "` + database + `"
  database_endpoint = "` + endpoint + `"
  name              = "` + name + `"
  crontab           = "` + crontab + `"
` + extra + `
}
`
}

func TestAccBackupSchedule_basic(t *testing.T) {
	containerID := acctest.RandomWithPrefix("tf-acc")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScheduleDestroyed(t),
		Steps: []resource.TestStep{
			{
				Config: testAccScheduleConfig(containerID, "tf-acc-basic", "0 3 * * *", `  ttl = "24h"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("ydbcp_backup_schedule.test", "id"),
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "status", "ACTIVE"),
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "enabled", "true"),
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "ttl", "24h"),
					// server defaults RPO to cron period + 1h when unset
					resource.TestCheckResourceAttrSet("ydbcp_backup_schedule.test", "recovery_point_objective"),
				),
			},
			{
				Config: testAccScheduleConfig(containerID, "tf-acc-basic", "0 4 * * *", `  ttl = "24h"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "crontab", "0 4 * * *"),
				),
			},
			{
				// removing ttl keeps the last value (the API cannot clear it)
				Config: testAccScheduleConfig(containerID, "tf-acc-basic", "0 4 * * *", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "ttl", "24h"),
				),
			},
			{
				Config: testAccScheduleConfig(containerID, "tf-acc-basic", "0 4 * * *", "  enabled = false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "enabled", "false"),
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "status", "INACTIVE"),
				),
			},
			{
				Config: testAccScheduleConfig(containerID, "tf-acc-basic", "0 4 * * *", "  enabled = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "enabled", "true"),
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "status", "ACTIVE"),
				),
			},
			{
				ResourceName:      "ydbcp_backup_schedule.test",
				ImportState:       true,
				ImportStateVerify: true,
				// imported state carries the server's canonical duration
				// spelling ("24h0m0s"), the pre-import state the config's ("24h")
				ImportStateVerifyIgnore: []string{"ttl"},
			},
		},
	})
}

func TestAccBackupSchedule_createDisabled(t *testing.T) {
	containerID := acctest.RandomWithPrefix("tf-acc")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckScheduleDestroyed(t),
		Steps: []resource.TestStep{
			{
				Config: testAccScheduleConfig(containerID, "tf-acc-disabled", "0 3 * * *", "  enabled = false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "enabled", "false"),
					resource.TestCheckResourceAttr("ydbcp_backup_schedule.test", "status", "INACTIVE"),
				),
			},
		},
	})
}

// TestAccBackupSchedule_disappears verifies that an out-of-band deletion is
// detected on refresh and planned as a re-create.
func TestAccBackupSchedule_disappears(t *testing.T) {
	containerID := acctest.RandomWithPrefix("tf-acc")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccScheduleConfig(containerID, "tf-acc-disappears", "0 3 * * *", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("ydbcp_backup_schedule.test", "id"),
					func(s *terraform.State) error {
						rs := s.RootModule().Resources["ydbcp_backup_schedule.test"]
						c := testAccClient(t)
						defer c.Close()
						_, err := c.BackupSchedule.DeleteBackupSchedule(context.Background(),
							&pb.DeleteBackupScheduleRequest{Id: rs.Primary.ID})
						return err
					},
				),
				ExpectNonEmptyPlan: true,
			},
		},
	})
}
