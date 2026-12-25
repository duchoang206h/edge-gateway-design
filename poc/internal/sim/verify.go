package sim

import (
	"bufio"
	"flag"
	"fmt"
	"os"

	"edgegw-poc/internal/outbox"
)

// Verify checks the core guarantee: every record a device saw acknowledged
// is present in the cloud, and no batch sequence number is missing.
func Verify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	ackedPath := fs.String("acked", "acked.log", "acked log written by the devices")
	cloudDB := fs.String("cloud-db", "cloud.db", "cloud database")
	fs.Parse(args)

	db, err := outbox.OpenDB(*cloudDB)
	if err != nil {
		return err
	}
	defer db.Close()

	inCloud := map[string]struct{}{}
	rows, err := db.Query(`SELECT key FROM records`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return err
		}
		inCloud[k] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()

	f, err := os.Open(*ackedPath)
	if err != nil {
		return err
	}
	defer f.Close()
	var acked, missing int
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		acked++
		if _, ok := inCloud[sc.Text()]; !ok {
			missing++
			if missing <= 10 {
				fmt.Println("missing:", sc.Text())
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}

	s, err := cloudStats(db)
	if err != nil {
		return err
	}
	var gaps int64
	for _, g := range s.BatchGaps {
		gaps += g
	}
	fmt.Printf("acknowledged to devices: %d\n", acked)
	fmt.Printf("unique records in cloud: %d\n", s.Records)
	fmt.Printf("acknowledged but missing in cloud: %d\n", missing)
	fmt.Printf("duplicate records absorbed by cloud: %d\n", s.DuplicateRecords)
	fmt.Printf("duplicate batch uploads absorbed by cloud: %d\n", s.DuplicateBatches)
	fmt.Printf("missing batch sequence numbers: %d %v\n", gaps, s.BatchGaps)
	if missing > 0 || gaps > 0 {
		return fmt.Errorf("FAIL: %d acknowledged records missing, %d batch gaps", missing, gaps)
	}
	fmt.Println("PASS: no acknowledged record lost")
	return nil
}
