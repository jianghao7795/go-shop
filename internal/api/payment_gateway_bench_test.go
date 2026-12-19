package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"shop/internal/model"
)

// Run with -benchtime=12x. Each iteration sends one synchronized wave of eight requests.
func BenchmarkPaymentGateway(b *testing.B) {
	gin.SetMode(gin.TestMode)
	const concurrency = 8
	for _, shared := range []bool{false, true} {
		for _, delay := range []time.Duration{0, 75 * time.Millisecond} {
			b.Run(fmt.Sprintf("same_order=%t/delay=%s", shared, delay), func(b *testing.B) {
				db, err := gorm.Open(sqlite.Open(filepath.Join(b.TempDir(), "orders.db")+"?_pragma=busy_timeout(2000)&_pragma=journal_mode(WAL)"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
				if err != nil {
					b.Fatal(err)
				}
				pool, err := db.DB()
				if err != nil {
					b.Fatal(err)
				}
				b.Cleanup(func() { pool.Close() })
				pool.SetMaxOpenConns(concurrency)
				pool.SetMaxIdleConns(concurrency)
				if err := db.AutoMigrate(&model.Order{}); err != nil {
					b.Fatal(err)
				}
				ordersPerWave := concurrency
				if shared {
					ordersPerWave = 1
				}
				orders := make([]model.Order, b.N*ordersPerWave)
				for i := range orders {
					orders[i] = model.Order{OrderNo: fmt.Sprintf("bench-%d", i), Status: model.OrderStatusPending, Amount: 100}
				}
				if err := db.CreateInBatches(&orders, 64).Error; err != nil {
					b.Fatal(err)
				}
				var calls atomic.Int64
				var cache alipaySDK
				payer := &mockPayer{preCreate: func(ctx context.Context, no, amount, subject string) (string, error) {
					if qr, ok := cache.cachedQR(no); ok {
						return qr, nil
					}
					calls.Add(1)
					if delay > 0 {
						select {
						case <-ctx.Done():
							return "", ctx.Err()
						case <-time.After(delay):
						}
					}
					qr := "local-test-" + no
					cache.cacheQR(no, qr)
					return qr, nil
				}}
				router := gin.New()
				router.POST("/api/orders/:id/pay", payOrder(db, payer, ""))
				elapsed := make([]time.Duration, b.N*concurrency)
				codes := make([]int, len(elapsed))
				b.ResetTimer()
				started := time.Now()
				for wave := 0; wave < b.N; wave++ {
					var wg sync.WaitGroup
					gate := make(chan struct{})
					for worker := 0; worker < concurrency; worker++ {
						index := wave*concurrency + worker
						id := orders[wave*ordersPerWave+worker%ordersPerWave].ID
						wg.Add(1)
						go func() {
							defer wg.Done()
							response := httptest.NewRecorder()
							req := httptest.NewRequest("POST", fmt.Sprintf("/api/orders/%d/pay", id), nil)
							<-gate
							start := time.Now()
							router.ServeHTTP(response, req)
							elapsed[index] = time.Since(start)
							codes[index] = response.Code
						}()
					}
					close(gate)
					wg.Wait()
				}
				duration := time.Since(started)
				b.StopTimer()
				var success []time.Duration
				counts := map[int]int{}
				for i, code := range codes {
					counts[code]++
					if code == 200 {
						success = append(success, elapsed[i])
					}
				}
				sort.Slice(success, func(i, j int) bool { return success[i] < success[j] })
				b.ReportMetric(float64(len(success))/duration.Seconds(), "success/s")
				b.ReportMetric(float64(len(codes)-len(success)), "errors")
				b.ReportMetric(float64(calls.Load()), "gateway-calls")
				if len(success) > 0 {
					b.ReportMetric(float64(success[(95*len(success)+99)/100-1])/float64(time.Millisecond), "p95-ok-ms")
				}
				b.Logf("requests=%d status=%v", len(codes), counts)
			})
		}
	}
}
