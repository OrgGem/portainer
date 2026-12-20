# Một Vector cho mỗi Docker host qua Agent hoặc Local

Nếu đã có Vector trên host, xem [Kết nối External Vector](LOG-EXTERNAL-VECTOR.md) để dùng chung giao diện mapping và hot reload qua Agent.

Áp dụng cho **Docker Standalone trên Linux** với Portainer Agent thông thường. Với Managed Vector, mỗi Docker daemon chạy một container `portainer-vector` cho tất cả các stack và container được duyệt. Docker Local qua Unix socket mặc định dùng [luồng local](LOG-MAPPINGS.md). Edge Agent đồng bộ có [chế độ thử nghiệm 11K](LOG-VECTOR-11K.md). Chưa hỗ trợ Edge Async, Swarm, Kubernetes hoặc Docker TCP trực tiếp. Xem thêm [Elasticsearch qua Vector](LOG-ELASTICSEARCH.md).

Xem [Đồng bộ log Host theo ngày](LOG-DAILY.md) để xuất file theo lịch, đặt tên và cấu hình trim trên Docker host của Managed Vector.

## Mount, biến môi trường và mạng của Vector

Global Admin mở **Log mappings → Collectors**, chọn môi trường rồi mở **Container settings** trước khi cài Vector. Nếu bỏ qua, Docker dùng mạng mặc định và Portainer giữ các mount có sẵn.

- **Docker network** chọn một mạng bridge local trên Docker host. Dùng **Refresh resources** để tải lại danh sách. Nếu xóa rồi tạo lại network cùng tên, hãy chọn lại vì Portainer kiểm tra cả ID.
- **Add mount** chọn volume đã có hoặc nhập đường dẫn tuyệt đối đã tồn tại trên host chạy Docker, ví dụ `/srv/shared`. Nhập đường dẫn bên trong container, ví dụ `/mnt/shared`. Mặc định chỉ đọc. Tối đa 16 mount bổ sung. Không ghi đè `/config`, `/exports`, `/var/lib/vector` hoặc socket Docker. Đích xuất log vẫn do rule và cấu hình lưu trữ quản lý.
- **Add variable** hoặc **Import .env** nhận tối đa 64 biến. File tối đa 32 KiB, mỗi dòng theo dạng `NAME=value`. Bỏ qua dòng trống và dòng chú thích bắt đầu bằng `#`. Giá trị giữ nguyên dấu nháy và ký hiệu `$`. Portainer lưu giá trị trong DB và Docker inspect có thể đọc được. Chỉ dùng cho dữ liệu không nhạy cảm. Khi sửa, để nguyên ô **Saved** để giữ giá trị.

**Start Vector** dùng lại thiết lập đã lưu. Để sửa trên collector dùng volume riêng, dừng các rule xuất log, đồng bộ cấu hình trống thành công rồi chọn **Stop Vector → Container settings → Save container settings**. Portainer thay và kiểm tra container rồi để ở trạng thái tạm dừng. Chọn **Start Vector** và bật lại các rule cần thiết. Dữ liệu phát sinh trong lúc dừng có thể bị bỏ lỡ. Luồng chuyển Local đang dùng thư mục xuất Host không hỗ trợ thay container tại đây. Gỡ collector vẫn giữ các volume và mạng người dùng đã chọn.

## Thử hot reload trên host được chọn

Trên **Portainer Server**, khai báo `PORTAINER_VECTOR_HOT_RELOAD=2,7` với các ID environment thử nghiệm, sau đó khởi động lại server. ID trong ví dụ cần thay bằng ID thực tế. Không đặt biến này trên Agent.

- **Agent mới** — Chọn **Install Vector**. Với Agent đã đăng ký và đang chạy, chọn **Sync configuration** để chuyển sang hot reload. Kiểm tra nhãn **Hot reload** sau khi đồng bộ. Agent ngoài danh sách tiếp tục restart khi đổi cấu hình.
- **Local mới** — Chỉ cài trên máy thử Linux dùng socket mặc định, chưa bật rule và không có `PORTAINER_LOG_EXPORT_ROOT` hoặc `PORTAINER_LOG_EXPORT_BUFFER_ROOT` trên server. Máy đã có thư mục xuất Host dùng quy trình riêng bên dưới. Tránh cấu hình một host qua cả Local và Agent khi còn reader cũ.
- **Phạm vi** — Chế độ đã đăng ký được lưu trong DB. Bỏ ID khỏi danh sách không đổi ngược collector đang hoạt động. Muốn ngừng thử, dừng từng rule, kiểm tra kết quả rồi dừng và gỡ collector theo hướng dẫn bên dưới. Đối soát volume trước khi bật lại luồng cũ.
- **Trạng thái** — `Running` cho biết tiến trình đang chạy. `Synced` xác nhận bản đã ghi vào DB sau khi đối chiếu host, container, lần khởi động, SHA-256 của file và ACK mang đúng revision, mã thao tác, bộ đếm. `Delivery unknown` yêu cầu kiểm tra tại đích. `Pending stop` nghĩa là yêu cầu dừng đã lưu và có thể vẫn có log được gửi. Chưa được xóa hoặc chỉnh sửa rule trong thời gian này.

Khi reload không được xác nhận, Portainer có thể chuyển qua `Rollback pending`, `Rolling back` và `Rolled back`. Server dựng lại bản đã xác nhận từ các nguồn còn quyền, kiểm tra digest rồi yêu cầu ACK mới. `Rolled back` có nghĩa bản mới chưa áp dụng. Đọc lỗi, sửa nguyên nhân và đồng bộ lại. Khi không xác minh được bản cũ, server yêu cầu dừng collector. Nếu trạng thái dừng chưa được xác nhận, kiểm tra trực tiếp trên host.

## Chuyển Local đang xuất Host sang Vector

**Chỉ thử trên dữ liệu có thể đối soát.** Khi chuyển luồng hoặc quay lại, một số sự kiện có thể thiếu trong file liên tục. Giữ lịch sử log Docker đủ lâu cho toàn bộ thời gian chuyển đổi và kiểm tra. Nếu ứng dụng cần ghi liên tục không mất dòng, giữ luồng mặc định.

1. Dùng một environment Local qua Unix socket trên server Linux. Chỉ bật quy tắc Host, tối đa 32 cặp quy tắc–replica. Chưa chuyển môi trường có liên kết S3 hoặc Loki, thư mục buffer riêng hay tác vụ ghi archive đang chạy.
2. Giữ nguyên `PORTAINER_LOG_EXPORT_ROOT`, `PORTAINER_VECTOR_BINARY`, quyền thư mục 0700 và quota. Đặt `PORTAINER_LOG_EXPORT_HOST_ROOT` bằng đường dẫn tuyệt đối trên Docker host tới **cùng thư mục**. [Overlay Compose](compose.log-export.yaml) lấy giá trị này từ `LOG_EXPORT_HOST_ROOT`. Thêm ID vào `PORTAINER_VECTOR_HOT_RELOAD` trên server.
3. Vector có thể tiếp tục ghi khi server offline. Dùng filesystem riêng có tổng dung lượng không vượt `PORTAINER_LOG_EXPORT_MAX_MIB`. Không tăng quota để bỏ qua kiểm tra. Khi dung lượng còn lại xuống tới ngưỡng nhỏ hơn giữa 5% quota và 64 MiB, server tạm ngưng các route Host ở lần đối chiếu kế tiếp.
4. Trong **Log mappings → Collectors**, chọn **Check migration**. Kiểm tra số rule, replica, quota và các mục bị chặn. Bước này kiểm tra mount bằng file tạm và xác thực cấu hình với Vector. Chọn **Switch to Vector** khi đã sẵn sàng. Portainer xác minh collector nhàn rỗi, dừng reader cũ và chờ writer ghi hết hàng đợi trước khi bật nguồn.
5. Đợi **Docker replay completed** và xem số dòng đã phục hồi. Khi thấy **Review**, đối chiếu quyền file, đường dẫn UTC và ID theo từng container. Đọc cả file giờ thông thường và file `HH.replay-<hash>.<codec>` cùng thư mục. Khi cần sắp xếp theo thời gian, thêm timestamp vào template và sắp xếp sau khi đọc các file. Thứ tự tên file không biểu thị thứ tự sự kiện.
6. Mở **Export now → Use migration time range** trước khi xác nhận để đối chiếu riêng từng rule với lịch sử Docker. File thủ công có thể trùng những dòng đã ghi. Chọn **Confirm output** sau khi kiểm tra. Server xác minh lại quyền, nguồn, file và tiến trình.
7. Để quay lại khi đang chạy, chọn **Schedule return to built-in writer**. Giữ các container nguồn hoạt động. Vector xác nhận mốc kết thúc qua reload, Portainer chờ qua mốc này, xác minh Vector đã dừng và yêu cầu Docker trả lịch sử từ đúng mốc đó rồi tiếp tục theo dõi. Kiểm tra lại dữ liệu sau khi quay về.
8. **Stop Vector** vẫn dừng ngay. Nếu đã dừng thủ công, đợi **Paused** rồi chọn **Return to built-in writer**. Khoảng tạm ngừng theo yêu cầu sẽ không được tự động xuất lại. Giữ mount, binary và quota ban đầu để dùng retention, xuất thủ công và quay lại.

### Cơ chế và giới hạn phục hồi

- Portainer lưu vị trí theo rule, lần bật và ID container. Với nhiều dòng cùng timestamp Docker, Portainer bỏ qua đúng số dòng đã xử lý tại mốc đó. Các dòng có nội dung giống nhau vẫn được giữ. Vector thu từ mốc chuyển, phần bù kết thúc ngay trước mốc này.
- File bù dùng tên cố định theo nguồn và lần chuyển, xuất nguyên tử bằng hard link trên filesystem Host và theo cùng chính sách retention liên tục. Nếu thử lại sau gián đoạn, Portainer kiểm tra nội dung file đã có. File khác nội dung sẽ chặn việc xác nhận. Kiểm tra filesystem hỗ trợ hard link và dùng mẫu đọc như `*.jsonl` thay cho tên giờ cố định.
- Khoảng bù tối đa một phút tính từ lúc bắt đầu dừng reader, tối đa 64 MiB đầu ra cho toàn bộ lần chuyển. Giữ lịch sử Docker trong suốt quá trình đối soát. Nguồn phải có timestamp theo thứ tự ổn định. Không đổi rule, quyền, replica hoặc mount trong lúc chuyển.
- **Pending** cho biết phần bù chưa được xác nhận. Kiểm tra quota, quyền, nguồn và lịch sử Docker. Server thử lại khi đối chiếu. **Needs review** có thể xuất hiện nếu ACK đến muộn, timestamp đảo thứ tự hoặc thao tác quay lại bị ngắt. Đối soát bằng **Export now**. Nếu không thể xác minh, dùng quy trình dừng thủ công rồi quay lại luồng cũ. **Synced** chỉ xác nhận cấu hình Vector. Không có cam kết phục hồi lịch sử đã bị Docker xoay mất, sự kiện rơi trước khi bắt đầu chuyển hoặc sự cố ghi tại sink.

## Cài đặt lần đầu

1. Với môi trường Agent, cài Portainer Agent trên host theo trình hướng dẫn **Environments → Add environment → Docker Standalone → Agent**. Cho phép Portainer Server kết nối đến Agent. Docker socket trên host cần nằm ở `/var/run/docker.sock`. Kiểm tra môi trường đã kết nối và có thể xem Containers.
2. Đăng nhập bằng tài khoản Global administrator. Trong **Log mappings → Collectors**, chọn **Docker environment** và đối chiếu **Docker host** với kết quả `docker info --format '{{.ID}}'` trên host.
3. Chọn **Install Vector → Confirm**. Portainer dùng kết nối Docker đã chọn để tải `timberio/vector:0.63.0-alpine` theo digest, tạo ba Docker volume và khởi động collector. Không cần mở thêm cổng hoặc cài Vector binary trên Portainer Server cho các host này.
4. Mở **Stacks → tên stack → Log export** hoặc **Containers → Logs → Log export mappings** trong đúng môi trường. Tạo đích Host và lưu quy tắc theo [hướng dẫn cấu hình](LOG-MAPPINGS.md). Bật **Start continuous export**. Global administrator cũng có thể liên kết đích S3 hoặc bật Loki nếu operator đã cấp đích cho environment.
5. Kiểm tra **Running**, thời điểm áp dụng và số cặp quy tắc–replica đã cấu hình trong **Collectors**. Đây là trạng thái tiến trình và cấu hình. Kiểm tra dữ liệu tại đích trước khi kết luận ghi thành công.

Chỉ cài trên host tin cậy. Docker socket được mount chỉ đọc nhưng quyền gọi Docker API qua socket vẫn tương đương quyền quản trị Docker. Vector có filesystem gốc và volume cấu hình chỉ đọc, bỏ toàn bộ Linux capabilities và không publish port. Cấu hình có thể chứa giá trị lọc. Giới hạn quyền đọc volume. Đừng đưa bí mật vào điều kiện lọc.

## Phân chia trách nhiệm

- Portainer Server lưu đăng ký theo environment, Docker daemon ID và container ID. Container mang nhãn `io.portainer.log-export.environment`. Nếu tên `portainer-vector` đang được dùng bởi container khác, Portainer từ chối quản lý container đó. Đăng ký cùng một host ở hai environment không tạo thêm collector.
- Server đối chiếu quyền người duyệt, stack, service và replica với Docker. Chỉ ID container đầy đủ đã xác minh mới vào danh sách nguồn. Trong lúc chờ quy tắc đầu tiên, Vector chỉ thu metric nội bộ rồi bỏ đi. Để loại một nguồn khỏi xuất log, đặt nhãn `io.portainer.log-export.exclude=true` rồi tạo lại container đó.
- Vector đọc log qua Docker socket ngay trên host. VRL lọc theo stream và trường đã tách từ văn bản, JSON, PostgreSQL jsonlog hoặc access log. Đầu ra có thể là JSONL, CSV, TSV hoặc [Raw text (.log)](LOG-MAPPINGS.md#tách-trường-từ-văn-bản-và-ghi-file-log). File CSV/TSV liên tục không có tiêu đề và mỗi trường có dấu ngoặc kép. File `.log` ghi giá trị của một trường trên mỗi dòng. Log ứng dụng đi trực tiếp từ host đến đích. Portainer Server không cần chuyển tiếp từng dòng log.
- Khi bật hoặc dừng rule, Portainer lưu yêu cầu vào DB và đối chiếu ngay. Tác vụ nền kiểm tra lại mỗi 15 giây. Helper tạm kiểm tra biểu thức động và chạy `vector validate --no-environment`, sau đó thay file bằng thao tác đổi tên trên cùng volume. Helper không có mạng hoặc socket Docker. Server đọc lại file để kiểm SHA-256 rồi gửi `SIGHUP` cho collector đang chạy ở chế độ hot reload.
- Vector ghi ACK nội bộ ngay cả khi ứng dụng không có log. Khi reload, bộ đếm phải tăng so với lần trước trên cùng tiến trình. Khi khởi động, Portainer kiểm tra ACK khởi động mới. Lịch sử ACK vượt 64 KiB được dọn trước lần áp dụng tiếp theo. Nếu không xác nhận được việc thu hồi, Portainer cố dừng cả collector trên host và cảnh báo. Điều này có thể ảnh hưởng tới những stack khác.
- Collector dùng `restart: unless-stopped`. Nếu mất kết nối đến server hoặc Agent, Vector tiếp tục dùng cấu hình gần nhất. Thay đổi quy tắc, thay thế replica hoặc thu hồi quyền chỉ có hiệu lực sau khi kết nối lại và đồng bộ thành công. Nếu cần ngừng khẩn cấp trong khi mất kết nối, quản trị viên host có thể dừng `portainer-vector` trên host. Khi kết nối trở lại, dùng **Stop Vector** trong Portainer để lưu trạng thái dừng.
- Mỗi host hỗ trợ tối đa 32 cặp quy tắc–replica. Yêu cầu bật mới vượt ngưỡng sẽ bị từ chối. Khi tăng số replica, ưu tiên giữ các route đang chạy còn quyền. Các replica vượt giới hạn chờ đến khi có chỗ. Log phát sinh trong thời gian restart có thể bị bỏ lỡ. **Export now** dùng được với Local mặc định và Local đã chuyển có giữ thư mục Host. Collector dùng volume riêng chỉ hỗ trợ xuất liên tục.

## Đích xuất

| Đích | Cấu hình và giới hạn                                                                                                                                                                                                                                                                                                                                                                                             |
| ---- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Host | Xem tên Docker volume tại **Collectors → Host exports**. Trong container, file nằm dưới `/exports/env-<id>/host-<destination>/.../rule-<id>/v<version>/YYYY/MM/DD/HH.<codec>` theo UTC. Local chuyển từ luồng mặc định dùng bind mount cũ và giữ retention của server. Với volume riêng của collector, server không quản lý quota hoặc retention. Theo dõi dung lượng và đặt chính sách lưu trữ riêng trên host. |
| S3   | Dùng [catalog S3](LOG-S3.md) với `EnvironmentID` của Agent. Vector nhận quyền từ IAM role khả dụng trên host. Server không chuyển AWS key. Kiểm tra quyền ghi, Lifecycle và kết nối từ host. Không dùng thao tác kiểm tra IAM của server để xác nhận role của host.                                                                                                                                              |
| Loki | Dùng [catalog Loki](observability/README.md) với `EnvironmentID` của Agent, endpoint HTTPS truy cập được từ host, tenant và datasource riêng. Chỉ hiện đích không yêu cầu `TokenFile`. File token trên server không được chuyển qua Agent. Giới hạn quyền truy cập dịch vụ thu log ở mạng và gateway.                                                                                                            |

Xem [thử nghiệm 11H](LOG-VECTOR-11H.md) để bật quota, retention tại host và hàng đợi đĩa cho collector mới. Theo mặc định S3 và Loki dùng hàng đợi trong bộ nhớ. Restart hoặc sự cố có thể làm mất dữ liệu chưa gửi. Volume `-data` dành cho dữ liệu nội bộ của Vector.

## Kiểm tra và gỡ cài đặt

Trên host, xem trạng thái, đường dẫn các file và lỗi của collector bằng các lệnh sau.

```sh
docker inspect portainer-vector --format '{{.State.Status}} {{.HostConfig.RestartPolicy.Name}}'
docker exec portainer-vector find /exports -type f
docker logs --tail 50 portainer-vector
```

**Sync configuration** buộc áp dụng lại cấu hình. **Stop Vector** tạm ngừng toàn bộ luồng trên host. **Start Vector** tiếp tục các quy tắc đã bật. Khi gỡ môi trường, hãy tắt các quy tắc, chọn **Stop Vector → Remove collector**, rồi mới ngắt Agent. Docker volume vẫn còn sau khi gỡ. Cài mới tạo các volume mới. Nếu container bị xóa ngoài Portainer và đăng ký cũ vẫn còn, **Install Vector** trên cùng host sẽ dùng lại tên volume cũ.

## Theo dõi yêu cầu áp dụng qua API

Giao diện dùng SDK sinh từ [OpenAPI](../../api/docs/openapi.yaml). Các ví dụ sau dùng ID giả. Thay ID và phiên bản bằng dữ liệu vừa đọc. Chỉ Global Admin có quyền bật, dừng hoặc truy vấn collector.

1. Đọc `GET /api/stacks/log-mappings?environmentId=7&detail=1`. Để dừng một nguồn đã biến mất, lấy ID rule và `SourceID` trong `Config.Rules`. Dùng `Config.Version` khi gửi thay đổi.
2. Gửi `PUT /api/stacks/log-mappings?environmentId=7&track=true`. Ví dụ dừng một rule trong stack.

   ```json
   { "Version": 4, "Action": "stop", "SourceID": "stack/18/1700000000", "ID": "6ba7b810-9dad-41d1-80b4-00c04fd430c8" }
   ```

3. Với collector đã đăng ký, các lệnh `start`, `start-search` và `stop` trả cấu hình cùng `Operation.ID` và `Operation.Revision`. HTTP 202 cho biết yêu cầu đã lưu và chưa xác nhận được. Đợi theo `Retry-After` rồi đọc `GET /api/stacks/log-mappings/collector?environmentId=7&requestId=<Operation.ID>`. Không gửi lại lệnh PUT để thăm dò.
4. Đối chiếu `Request.ID` và `Request.Revision`. Chỉ coi cấu hình đã áp dụng khi `Running`, `SyncState=Synced`, `AppliedRevision=DesiredRevision` đạt ít nhất revision yêu cầu, không còn `PendingStop`, lỗi hoặc mất kết nối. Một lệnh dừng cũng có thể hoàn tất khi toàn bộ collector đã được xác minh ở trạng thái `Paused`. ID của lần reload nội bộ `OperationID` có thể thay đổi khi retry hoặc rollback.
5. HTTP 409 khi truy vấn mã cũ nghĩa là đã có yêu cầu thay thế hoặc collector không còn đăng ký. Đọc lại trạng thái hiện tại. Với PUT không truyền `track=true`, client cũ vẫn nhận 409 nếu đã lưu nhưng chưa đồng bộ. Đọc lại cấu hình trước khi thử lại. Lưu bản nháp không khởi động luồng.
6. Kiểm tra `GET /api/stacks/log-mappings/runtime?environmentId=7&ruleId=<ID>` cho từng rule. Khi mất kết nối, Vector có thể tiếp tục xuất theo bản trước. Đợi hết **Pending stop** trước khi chỉnh sửa hoặc xóa. Mục **Collectors** liệt kê ID trong `BlockingRules` đang giữ collector. **Delivery unknown** yêu cầu kiểm tra file hoặc đích nhận riêng.

## Kiểm thử trong repo

Chạy với Vector 0.63.0 để kiểm tra cả cấu hình và thực thi VRL.

```sh
TEST_VECTOR_BINARY=/path/to/vector go test -count=1 ./api/stacks/logexport ./api/http/handler/stacks -run Collector
pnpm exec vitest run app/react/portainer/log-mappings/CollectorPanel.test.tsx
```

Bài tích hợp sau tạo container, volume và một Agent tạm. Chỉ chạy trên Docker Standalone thử nghiệm riêng với socket mặc định, chưa cài collector. Cần có image `alpine:latest`, `portainer/agent:2.45.3` và image Vector theo digest trong [log_collector.go](../../api/http/handler/stacks/log_collector.go). Bài thử chạy Local và Agent lần lượt trên cùng daemon, phát bản ghi mô phỏng PostgreSQL và đọc file JSONL thực tế.

```sh
bash deploy/standalone/tests/vector_recovery.sh
```

Script dùng tên và nhãn tách riêng qua Go overlay. Bài thử đóng và mở lại BoltDB, tạo handler mới, ngắt Agent tạm khi dừng rule, khôi phục kết nối và restart Vector. Bài thử không khởi động lại toàn bộ Portainer Server.

Để đo khoảng trống khi chuyển Local và quay lại, chạy `bash deploy/standalone/tests/vector_handoff.sh` từ gốc repo trên Linux với Docker thử nghiệm riêng, có sẵn Alpine và Vector như trên. Bài thử dùng volume tạm và hai container phát ID tăng dần trên stdout và stderr ở tốc độ khác nhau. Bài thử đọc cả các file bù, kiểm tra từng khoảng ID với bản xuất thủ công và báo lỗi khi thiếu hoặc trùng trong khoảng đã quan sát.

### Diễn tập 11G.6 với hai Docker daemon

Chỉ chạy trên **máy Linux thử nghiệm** có Docker socket mặc định, Go theo repo, Python 3.10+, quyền chạy Docker lồng nhau và đủ dung lượng tạm. Script tạo một daemon thứ hai trong container `--privileged` chạy Docker rootless. Portainer thử nghiệm quản lý socket Local và Agent của daemon thứ hai. Cổng HTTP Portainer chỉ được xuất trên loopback. Loki, Grafana và bộ nhận PUT dùng chung mạng với Vector thử nghiệm, không xuất cổng ra host. Chỉ đưa dữ liệu giả vào bài thử.

Cache sẵn `docker:29-dind-rootless`, `portainer/portainer-ce:2.45.3`, `portainer/agent:2.45.3`, `alpine:latest`, `postgres:17-alpine`, `python:3.13-alpine`, `grafana/loki:3.6.7`, `grafana/grafana:12.4.2` và `timberio/vector:0.63.0-alpine`. Image Vector phải khớp digest ghim trong repo. Chạy từng lệnh từ gốc repo.

```sh
bash deploy/standalone/tests/vector_acceptance.sh
bash deploy/standalone/tests/vector_recovery.sh
bash deploy/standalone/tests/vector_handoff.sh
```

- [Hai daemon](tests/vector_acceptance.sh) dùng Go overlay đổi tên, nhãn và tham chiếu image sang ID đã kiểm vì Docker save/load không giữ digest. Bản build tạm chuyển sink Loki sang loopback và chuyển sink S3 sang [bộ nhận PUT](tests/fixtures/vector_objects.py), dùng thông tin xác thực giả, đặt BatchSeconds bằng 2 trong danh sách đích thử nghiệm. Agent cũng gửi đến bộ nhận Elasticsearch Bulk giả lập. Không phát hành binary này. Bài thử không cần tài khoản AWS.
- [Kịch bản](tests/vector_acceptance.py) dùng API Portainer tạo stack PostgreSQL, gửi SQL từ hai client, đọc JSONL, giải nén từng object và so sánh danh sách ID cùng loại lệnh. Truy vấn Loki dùng selector nguồn không lọc theo user để phát hiện cả log App B bị gửi nhầm. Sau đó chạy chính biểu thức panel App A qua datasource Grafana. Bản dashboard tạm dùng ID stack mới.
- Khi Portainer hoặc Agent offline, **Vector tiếp tục chạy cấu hình đã được xác nhận**. Nhật ký kiểm thử ghi lại revision, bộ đếm reload và SHA trước/sau lệnh dừng chờ. Nếu môi trường đã mất kết nối, chỉ coi thao tác dừng có hiệu lực khi xác nhận được trên host. Hãy tính tới độ trễ này khi thu hồi quyền.
- [Phục hồi](tests/vector_recovery.sh) kiểm tra riêng rollback, tín hiệu, ACK, thu hồi quyền và restart Vector trên cả hai đường kết nối. [Chuyển đổi Local](tests/vector_handoff.sh) còn tạo tmpfs riêng 4 MiB để kiểm tra việc tạm ngừng và cho phép lại route khi dung lượng đi qua ngưỡng dự trữ. Quota của môi trường đang chạy không thay đổi.

Để đổi phiên bản Vector, gắn lại worker sau khi đổi ID, kiểm tra kích thước file log Docker và chạy thử mất kết nối kéo dài, xem [quy trình 11J](LOG-VECTOR-11J.md).

Kết quả thử nghiệm và phạm vi còn lại được ghi trong [kế hoạch 11G](LOG-VECTOR-11G-PLAN.md).
