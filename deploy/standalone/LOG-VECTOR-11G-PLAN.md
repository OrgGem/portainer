# Phase 11G · Hot reload Vector cho Docker Local và Portainer Agent

**Kế hoạch triển khai · 13/12/2026 · `codex/standalone-stack-controls`**

Đã có bản thử nghiệm 11G.1–11G.3, chuyển Local dùng Host trong 11G.4 và API, SDK, giao diện 11G.5. Đã chạy các ca 01–06 của 11G.6 trong môi trường cô lập. Chờ review trước khi mở rộng. Chưa chuyển các host đang hoạt động. Hướng dẫn vận hành hiện tại nằm ở [Agent](LOG-AGENT.md), [Log mappings](LOG-MAPPINGS.md), [S3](LOG-S3.md) và [Loki/Grafana](observability/README.md).

## Mốc review đầu tiên

- **Phạm vi chạy thử** — Đăng ký theo daemon, khóa theo environment và daemon, bảo vệ thao tác xóa hoặc đổi host, lưu yêu cầu dừng. Kiểm tra regex bằng Vector, thay file nguyên tử, kiểm SHA-256, gửi SIGHUP, kiểm ACK và chỉ ghi nhận revision sau xác minh. Xem [cấu hình theo ID](LOG-AGENT.md).
- **Bằng chứng** — [TestCollectorLive](../../api/http/handler/stacks/log_collector_live_test.go) dùng Vector 0.63.0, qua Local rồi Agent 2.45.3 trên cùng daemon. Chạy với tên và nhãn riêng qua Go overlay để giữ nguyên demo. Mỗi lượt có bốn lần reload với PID và thời điểm khởi động giữ nguyên. JSONL lần lượt chỉ chứa A, im lặng, chỉ chứa B, im lặng. Trước lệnh dừng cuối, bài thử mô phỏng mất lần ghi DB xác nhận B bằng cách phục hồi bản ghi đang xác minh. Đây là dữ liệu mô phỏng PostgreSQL, chưa đối soát Loki và Grafana.
- **Kiểm tra độc lập** — [TestCollectorRecovery và TestCollectorFailClosed](../../api/http/handler/stacks/log_apply_test.go) thử lỗi DB, đổi tiến trình và sai SHA. [TestCollectorOfflineIntent](../../api/http/handler/stacks/log_collector_test.go) kiểm tra yêu cầu dừng khi offline và chặn xóa rule. CI đã thêm package logexport, Vector ghim theo digest và test giao diện log-mappings.

## Mốc review thứ hai

- **Rollback có xác minh** — [TestCollectorLive](../../api/http/handler/stacks/log_collector_live_test.go) đổi `data_dir` để tạo cấu hình qua được bước validate nhưng bị từ chối khi reload. Cả hai kết nối đều phục hồi revision 2 sau khi yêu cầu revision 3. Vector xác nhận bằng ACK mới, giữ PID và tiếp tục lọc A. Mỗi kết nối có năm lần reload thành công tính cả rollback. [Mã phục hồi](../../api/http/handler/stacks/log_rollback.go) từ chối bản cũ khi quyền, nguồn hoặc digest không còn hợp lệ.
- **Local có dữ liệu** — [Quy trình thử nghiệm](LOG-AGENT.md#chuyển-local-đang-xuất-host-sang-vector) dùng bind mount hiện tại, giữ quy tắc, retention và xuất thủ công. [Bài so sánh](../../api/stacks/logexport/handoff_test.go) kiểm tra JSONL, PostgreSQL, CSV và TSV ở mức giá trị trường, kể cả lọc, múi giờ và che dữ liệu. VRL đã sửa việc mất tên trường khi che dữ liệu. Thay đổi VRL có thể làm Agent ngoài nhóm thử nghiệm restart khi đồng bộ, cần chọn thời điểm nâng cấp phù hợp.
- **Đo trước khi bổ sung cơ chế bù** — [Bài thử chuyển Local](tests/vector_handoff.sh) phát 4 dòng/giây. Hai lượt cuối thiếu lần lượt 7 và 12 dòng lúc chuyển, mỗi lượt thiếu thêm 3 dòng lúc dừng và quay lại. Không phát hiện trùng ID. Ở lượt cuối có 51 dòng trong khoảng 66 ID. Bài thử dùng Export now trên lịch sử Docker còn đủ để xác minh toàn bộ ID, không ghi bù vào file liên tục. Retention chỉ chạy preview.

## Mốc review thứ ba

- **Bù dữ liệu trên Host** — [Mã đối soát](../../api/http/handler/stacks/log_replay.go) giữ mốc riêng cho từng rule, lần bật và ID container. Khoảng thời gian bù kết thúc trước mốc Vector bắt đầu ghi. [File bù](../../api/stacks/logexport/replay.go) theo giờ UTC nằm cùng thư mục và dùng cùng retention với file liên tục. Xem [cách đọc và giới hạn](LOG-AGENT.md#cơ-chế-và-giới-hạn-phục-hồi).
- **Quay lại có kế hoạch** — Chọn **Schedule return to built-in writer** khi Vector đang chạy. Cơ chế này dùng reload có ACK để giới hạn thời gian ghi của Vector và đọc từ Docker kể từ đúng mốc đó. Lần đầu thử hai nguồn ghi nhanh, hàng đợi thiếu 16 dòng lúc quay lại. Luồng đọc lịch sử hiện chờ writer khi đầy hàng đợi. Lệnh dừng thủ công vẫn giữ nguyên ý nghĩa tạm ngưng.
- **Kết quả** — [Bài thử hai nguồn](tests/vector_handoff.sh) phát ID tuần tự trên stdout mỗi 250 ms và stderr mỗi 80 ms. Hai lượt cuối đối chiếu lần lượt 138 + 423 dòng và 159 + 464 dòng. Trong đó có 130 và 122 dòng phục hồi. Không thấy ID thiếu hoặc trùng trong từng khoảng từ ID đầu tiên tới ID cuối cùng, tính cả file giờ và file bù. Ở lượt cuối, phép đo từ lúc yêu cầu đến lúc đọc và kiểm tra dữ liệu mất khoảng 19,3 giây khi chuyển và 15,3 giây khi quay về.
- **Hai Docker daemon** — Đã thử Local trên daemon chính và Agent 2.45.3 trên daemon Docker rootless thứ hai trong cùng máy Cloud. Agent dùng mạng thử nghiệm nội bộ, truy cập qua IP bridge thay vì cổng public. Go overlay trong bài Agent chọn image theo ID bất biến đã so với image ghim vì Docker save/load không giữ repository digest. [TestCollectorLive](../../api/http/handler/stacks/log_collector_live_test.go) xác nhận rollback và năm lần reload giữ nguyên PID. Hai bài chạy riêng, chưa thử một Portainer quản lý đồng thời hai máy vật lý.
- **Còn mở** — Kiểm thử chuyển qua giờ UTC, xoay log, crash và gián đoạn mạng giữa hai máy. Hoàn thiện API và SDK, đối soát dữ liệu đích thực. S3, Loki và disk buffer ở Local vẫn dùng luồng mặc định.

## Mốc review thứ tư · 14/12/2026

- **API và SDK** — Đã mô tả 11 thao tác trên 5 đường dẫn, chạy `make generate-api` và kiểm tra OpenAPI. Giao diện Log mappings, stack, container, S3 và retention dùng SDK. [Hợp đồng theo dõi](LOG-AGENT.md#theo-dõi-yêu-cầu-áp-dụng-qua-api) giữ HTTP 409 cho client cũ. Khi bật `track=true`, thay đổi đã lưu mà chưa xác nhận được trả 202. Mã yêu cầu được lưu trong cùng giao dịch với thay đổi quy tắc. Truy vấn đã bị thay thế trả 409.
- **Mất kết nối** — [TestCollectorLive](../../api/http/handler/stacks/log_collector_live_test.go) dừng Agent tạm khi rule B đang chạy. Portainer lưu lệnh dừng, trả 202 và giữ revision 5. Một dòng thử B vẫn ra Host trong lúc Agent offline. Sau khi mở lại BoltDB và khôi phục đúng endpoint, revision 6 được xác nhận, không còn pending stop. Đổi cổng Agent trong lần thử đầu đã bị cơ chế khóa host chặn. Script nay giữ nguyên cổng trong suốt bài thử.
- **Khôi phục trạng thái** — Cả Local lẫn Agent đọc lại ACK từ trạng thái DB đang xác minh mà không gửi tín hiệu lần hai. Sau khi Docker thực sự restart Vector, kiểm tra lại tiến trình trước khi báo Synced. [TestCollectorInterruptedApply](../../api/http/handler/stacks/log_apply_test.go) mô phỏng lỗi trước và sau đổi tên, trước và sau gửi tín hiệu, sau ACK khi ghi DB. Bài hồi quy chuyển Local và quay về đối chiếu 133 dòng stdout và 394 dòng stderr, trong đó bù 124 dòng. Không thấy thiếu hoặc trùng ID trong khoảng đo.
- **Giới hạn** — Bài khôi phục dùng hai cách kết nối lần lượt trên cùng daemon. Thử nghiệm daemon riêng ở mốc trước chưa bao gồm toàn bộ ca mới. Đóng mở BoltDB và tạo lại handler mô phỏng khôi phục server ở tầng ứng dụng. Vẫn cần thử dừng đột ngột toàn tiến trình, hai máy độc lập, qua giờ UTC, xoay log và đối soát PostgreSQL, Loki/Grafana, S3 trên đích riêng. Giữ nguyên phạm vi thử nghiệm Local Host.

## Mốc review thứ năm · 14/12/2026

**11G.6 — Kết quả thử nghiệm cô lập.** Dùng một Portainer build từ mã nguồn trên nhánh, Agent 2.45.3 và Vector 0.63.0. [Cách chạy](LOG-AGENT.md#diễn-tập-11g6-với-hai-docker-daemon) mô tả các thay đổi riêng cho môi trường thử nghiệm. Không đổi collector của demo.

| Ca              | Kết quả                                                                                                                                                                                                                                                                                                                                                                                                             |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 01 · Kết nối    | Một server quản lý đồng thời Local và Agent trên hai daemon khác ID. Đã đối chiếu ID container với Docker. Environment thứ ba trỏ lại daemon Local bị từ chối cài trùng với HTTP 409.                                                                                                                                                                                                                               |
| 02 · PostgreSQL | Mỗi đợt chính phát 10 cặp UPDATE và SELECT từ mỗi ứng dụng. Đối chiếu đủ 60 câu của App A qua ba đợt trước, trong và sau gián đoạn. Host, object gzip, Loki và panel Grafana cùng khớp từng mã và loại lệnh. Không có B trong dữ liệu thô.                                                                                                                                                                          |
| 03 · Hot reload | Hai kết nối đã thử đổi A sang B, dừng và bật lại A. Vector giữ nguyên tiến trình qua reload. Cấu hình bị từ chối lúc reload quay về revision 2, không xác nhận nhầm revision 3. Kiểm tra cả khi nguồn im lặng và khi có tải.                                                                                                                                                                                        |
| 04 · Gián đoạn  | Hai lần SIGKILL toàn bộ Portainer, lần thứ hai khi đã lưu yêu cầu dừng và Agent offline. Vector trên cả hai daemon giữ PID và tiếp tục xuất. Khi khôi phục, yêu cầu dừng được xác nhận sau đúng một reload trên Agent. Kiểm tra riêng thu hồi quyền admin trên cả hai kết nối. Các lỗi giữa từng thao tác ghi, gửi tín hiệu và chốt DB được mô phỏng.                                                               |
| 05 · Nguồn      | [TestCollectorCapacityKeepsActiveRoutes](../../api/http/handler/stacks/log_apply_test.go) kiểm tra 32 → 33 → 32 với cấu hình thật và ACK giả lập. Mô phỏng lỗi Docker tạm thời và 404 liên tiếp. Thay service bằng hai replica thật, xác minh ba rule có sáu route đúng container. Sau khi xóa stack, hết route, dọn được rule mất nguồn. Xóa environment có collector trả 409.                                     |
| 06 · Lưu trữ    | Đã xoay Docker json-file, giữ Loki ở trạng thái ngừng xử lý tạm thời, thử S3 trả 503 rồi nhận lại cùng key và nội dung. Đổi tenant Loki làm mất hiệu lực phê duyệt cũ. Bốn sự kiện trong lúc chờ chỉ được đối chiếu ở Host, không có ở hai tenant. Sáu sự kiện sau khi duyệt chỉ đến tenant mới. Host đạt 70 dòng. Vector ghi đúng file 23 và 00 UTC qua giao thừa với timestamp tổng hợp, cả khi sự kiện đến muộn. |
| 06 · Quay lui   | Chuyển Local sang Vector trong 17,0 giây và quay lại trong 15,3 giây, tính cả thời gian kiểm tra. Có 150 dòng stdout và 446 dòng stderr, gồm 130 dòng bù. Không thấy ID thiếu hoặc lặp trong khoảng đo. Retention preview không xóa file. Với tmpfs 4 MiB còn 128 KiB, bước chọn route tạm ngừng Host và cho phép lại sau khi có dung lượng.                                                                        |

**Giới hạn trước khi mở rộng.** Hai daemon cùng máy Cloud. Cần xác minh kết nối liên máy và hạ tầng đích thật trước rollout. S3 dùng bộ nhận PUT mô phỏng lỗi, chưa xác minh IAM, TLS, bucket policy hay thời gian gom lô mặc định trên AWS. Truy vấn dashboard chạy qua API Grafana, chưa kiểm tra hiển thị bằng trình duyệt. Chưa thử gián đoạn dài hay hàng đợi đầy. Chưa thay đổi chính sách buffer và quota của 11H. Không suy ra bảo đảm giao nhận đúng một lần từ các khoảng ID đã đo.

## Mục tiêu và thứ tự thực hiện

Mỗi Docker daemon có một Vector thu log liên tục. Portainer chọn Unix socket hoặc Agent qua [Docker Client Factory](../../api/docker/client/client.go). Hai đường kết nối dùng chung bộ sinh cấu hình, quy trình áp dụng, cách xác nhận và màn hình quản lý.

**Điều kiện báo thành công** — Portainer chỉ hiển thị `Synced` khi đã đối chiếu cấu hình mong muốn, SHA-256 của file trên host và xác nhận mới từ đúng tiến trình Vector, rồi ghi thành công kết quả vào DB. Một đích như Loki vẫn có thể đang lỗi khi cấu hình đã đồng bộ.

| Bước  | Kết quả bàn giao                                          | Điều kiện chuyển bước                                           |
| ----- | --------------------------------------------------------- | --------------------------------------------------------------- |
| 11G.1 | Quản lý một collector mỗi daemon, bảo vệ đăng ký và quyền | Không cài trùng hoặc quản lý nhầm host                          |
| 11G.2 | Kiểm tra file ứng viên, thay file nguyên tử, gửi `SIGHUP` | Bản lỗi bị chặn. Bản hợp lệ giữ nguyên tiến trình               |
| 11G.3 | Xác nhận từ Vector, phục hồi sau gián đoạn                | Không báo thành công giả trong bài thử ngắt đồng bộ             |
| 11G.4 | Chuyển xuất liên tục của Local theo từng host             | Một luồng ghi, giữ đường dẫn, quyền và chính sách lưu trữ       |
| 11G.5 | API và UI thống nhất, quản lý rule mất nguồn              | Người vận hành phân biệt được đã lưu, đã áp dụng và đã giao log |
| 11G.6 | Kiểm thử tích hợp, chạy thử và diễn tập quay lui          | Có bằng chứng trên hai daemon độc lập trước khi mở rộng         |

Mỗi bước là một nhóm thay đổi có thể review riêng. Viết test hồi quy cùng bước sửa lỗi. Giữ tính năng mới ở chế độ thử trên host được chọn cho đến khi hoàn thành 11G.6.

**Phạm vi** — Linux Docker Standalone qua Unix socket và Agent thường. Giữ luồng **Export now** của Local, kể cả binary dùng cho filter. Giữ các liên kết Grafana và cách khai báo đích hiện có. Chưa mở rộng sang Edge, Swarm, Kubernetes, Docker TCP trực tiếp hoặc đích mới.

### Mốc xuất phát

- [Agent](../../api/http/handler/stacks/log_collector.go) đang dừng container, ghi thẳng `managed.json`, khởi động và kiểm tra `Running` sau 800 ms. [Local](../../api/http/handler/stacks/log_fanout.go) đọc Docker logs bằng Go, chia luồng rồi gửi dữ liệu qua stdin. [Host writer](../../api/stacks/logexport/host.go) giữ cấu hình tĩnh khi đổi rule.
- Thử nghiệm riêng với Vector 0.63.0 và Agent 2.45.3 đã đổi filter A → B, tắt hết rule và bật lại qua cả hai kết nối, không đổi PID. Hai lượt dùng chung một daemon. Khi cố ý thay bằng file lỗi, file đã ở bản 3 nhưng tiến trình còn chạy bản 2. Có lúc mã bản 5 xuất hiện trước khi bộ đếm reload tăng.
- **Việc đầu tiên** — Đối chiếu workspace với `aedc2115`. Phần log còn có file chưa được Git theo dõi. Tách mốc cơ sở chạy được gồm Go, VRL nhúng, UI, test và tài liệu liên quan. Kiểm tra từ checkout sạch trước khi chia thay đổi 11G. Giữ nguyên các thay đổi ngoài phạm vi và luôn loại `rep_references/`.

## 11G.1 · Đăng ký, quyền sở hữu và vòng đời

**Điểm sửa** — [log_collector.go](../../api/http/handler/stacks/log_collector.go), [log_runtime.go](../../api/http/handler/stacks/log_runtime.go), [log_mappings.go](../../api/http/handler/stacks/log_mappings.go), [xóa](../../api/http/handler/endpoints/endpoint_delete.go) và [sửa environment](../../api/http/handler/endpoints/endpoint_update.go).

**Thay đổi đầu tiên để review** — Mở rộng [TestCollectorScope](../../api/http/handler/stacks/log_collector_test.go) với Docker client giả lập cho Local và Agent. Dùng cùng daemon ID, gửi hai yêu cầu cài đồng thời và chứng minh chỉ có một đăng ký. Đọc lại đăng ký Agent cũ sau khi khởi động lại. Giữ luồng xuất Local hiện hành trong bài thử này.

- [ ] Tách quản lý vòng đời, lưu trạng thái và thao tác Docker khỏi HTTP handler. Dùng một interface Docker nhỏ để thử lỗi ở từng lệnh. Giữ kiểm tra quyền theo environment và xác nhận Docker host ID khi cài.
- [ ] Đọc được đăng ký cũ `collector/<environmentId>`. Bổ sung chỉ mục duy nhất theo daemon ID và khóa cùng đơn vị này cho cài, đồng bộ, dừng, gỡ và chuyển đổi. Xác minh ID container, nhãn chủ quản, volume, image đã cài và daemon trước khi thao tác. Tách phiên bản đã cài khỏi phiên bản mong muốn.
- [ ] Nếu Local và Agent cùng trỏ một daemon, giữ environment đã đăng ký làm chủ. Chặn cài lần hai, kể cả hai yêu cầu đồng thời. Khi có hai luồng cũ đang chạy, báo xung đột để Global Admin chọn chủ và đối soát rule trước khi chuyển. Không tự gộp quyền, đích hoặc log giữa hai environment.
- [x] Trước khi xóa đơn lẻ, xóa hàng loạt hoặc đổi host, kiểm tra mọi đăng ký liên quan. Nếu còn collector, trả hướng dẫn dừng và gỡ trên host cũ. Host offline giữ đăng ký và cảnh báo khả năng vẫn gửi log. Kiểm tra lại trong giao dịch DB để ngăn cài đồng thời. Thao tác Docker chạy bên ngoài giao dịch.
- [x] Tách dừng một rule khỏi **Stop Vector** trên toàn host. Lưu trạng thái tạm dừng trước khi dừng container. Tác vụ nền phải tôn trọng trạng thái này cả sau khi Portainer khởi động lại. Gỡ collector giữ lại volume.

**Nghiệm thu** — Thử đăng ký cũ, container lạ hoặc đổi tên, đổi digest, hai endpoint cùng host, hai host khác nhau, người thiếu quyền và xóa theo lô. Chỉ Global Admin quản lý collector và bật/tắt xuất. Quyền quản lý bản nháp theo environment giữ nguyên.

## 11G.2 · Chuẩn bị file và hot reload

**Điểm sửa** — [CollectorConfig](../../api/stacks/logexport/collector.go), [kiểm tra filter](../../api/stacks/logexport/filter.go), [VRL đầu vào](../../api/stacks/logexport/collector_input.vrl) và các bước ghi, áp dụng trong [log_collector.go](../../api/http/handler/stacks/log_collector.go).

1. Lập danh sách route từ rule đã bật, người duyệt còn quyền, đích còn đúng liên kết và container ID đầy đủ đã xác minh. Dùng chung cách chọn replica cho runtime và danh sách xuất liên tục. Chỉ rule service đang bật mới thay thế rule toàn stack trên cùng đích.
2. Phân biệt Docker timeout/5xx với nguồn đã xóa và quyền đã thu hồi. Tạm hoãn thay đổi phụ thuộc vào dữ liệu thiếu, báo nguồn lỗi và thử lại. Xác minh lại khi gặp 404. Luôn xử lý riêng các yêu cầu dừng và thu hồi đã biết.
3. Giữ giới hạn 32 cặp rule–replica và 2 MiB cấu hình. Từ chối bật mới nếu vượt giới hạn. Khi scale tự động, giữ các route hợp lệ còn quyền theo thứ tự ổn định, đánh dấu các replica dư đang chờ chỗ. Khi không còn nguồn, dùng cấu hình nhàn rỗi chỉ có dữ liệu nội bộ. Tránh `docker_logs` với danh sách cho phép rỗng.
4. Sinh file ứng viên trong cùng volume với `/config/managed.json`. Helper tạm dùng đúng image đã ghim, không nối mạng, không gắn Docker socket hoặc log ứng dụng. Chạy `vector validate --no-environment` và thực thi thử từng biểu thức động bằng Vector, kể cả các điều kiện có thể bị bỏ qua bởi AND/OR. Trả vị trí điều kiện lỗi.
5. Kiểm tra lại yêu cầu còn hiệu lực, đổi tên file nguyên tử rồi đọc lại để so SHA-256. Collector chính chỉ đọc volume cấu hình. Dùng helper chỉ đọc để kiểm tra qua Docker API. Cách này đã chạy được khi đọc trực tiếp từ collector gặp lỗi remount rootless và exec qua Agent trả HTTP 400.
6. Khi collector đang chạy, gửi một `SIGHUP` qua Docker API và chuyển sang chờ xác nhận. Dùng duy nhất cơ chế này, tắt theo dõi file tự động. Chỉ dùng start khi khởi động và dùng quy trình thay container riêng khi đổi image hoặc mount. Dọn helper và file tạm kể cả khi request bị ngắt.

**Nghiệm thu** — Bản hợp lệ đổi kết quả lọc và giữ ID, PID, `StartedAt`, số lần restart. Bản lỗi cú pháp, regex `\Qapp_a\E`, thiếu dung lượng hoặc lỗi ghi trước khi đổi tên giữ nguyên file cũ. Lỗi sau khi đổi tên đi qua 11G.3. Chưa công bố thành công cho người dùng ở bước gửi tín hiệu.

## 11G.3 · Xác nhận, đồng bộ bù và thu hồi

**Điểm sửa** — [lưu rule](../../api/stacks/logexport/config.go), [xử lý thay đổi](../../api/http/handler/stacks/log_mappings.go), [trạng thái runtime](../../api/http/handler/stacks/log_jobs.go) và bộ quản lý ở 11G.1.

### Dữ liệu cần phân biệt

| Dữ liệu                                                      | Cách dùng                                                                                                                      |
| ------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------ |
| `Config.Version`, `Rule.Version` hiện có                     | Kiểm soát sửa đồng thời, lịch sử và đường dẫn. Lưu bản nháp không tự reload                                                    |
| `DesiredRevision`, `AppliedRevision`                         | Phiên bản cấu hình chạy mong muốn và lần xác nhận gần nhất. Thay replica hoặc thu hồi quyền cũng có thể làm đổi phiên bản chạy |
| `OperationID`, dấu vân tay nội dung, SHA-256 file            | Mã mới cho mỗi lần áp dụng. So sánh nội dung logic trước khi gắn mã để tránh reload lặp. Tính SHA trên file cuối cùng          |
| `ContainerID`, `StartedAt`, mốc đọc ACK, bộ đếm trước reload | Xác định tiến trình và phân biệt xác nhận mới với dữ liệu còn lại trên volume                                                  |
| Trạng thái, lỗi, thời điểm, số route đã xác nhận             | Lưu bền vững để UI hiển thị sau khi mất kết nối hoặc khởi động lại                                                             |

### Quy trình xử lý

- [ ] Trong cùng giao dịch với thay đổi rule đang chạy, lưu yêu cầu đồng bộ. Ghi trạng thái đang áp dụng và mốc quan sát trước khi sửa host. Worker có vòng đời riêng với HTTP request, chạy ngay khi nhận yêu cầu, khi khởi động và đối chiếu lại theo chu kỳ hiện có 15 giây.
- [x] Thêm nhánh nội bộ vào cả cấu hình hoạt động và nhàn rỗi. Vector lấy `started_total` và `reloaded_total` từ `internal_metrics`, gắn revision và mã lần áp dụng qua VRL, loại trùng rồi ghi xác nhận (ACK) vào vùng riêng trong volume dữ liệu. Giới hạn lịch sử và lượng đọc. Không ghi nội dung log, điều kiện lọc hay thông tin xác thực vào ACK.
- [x] Khi reload, cần ACK mới mang đúng revision và mã lần áp dụng, **đồng thời** bộ đếm reload phải tăng so với mốc trước tín hiệu trên cùng tiến trình. Khi tiến trình đổi, kiểm tra lại lần khởi động với bằng chứng mới. Nếu mốc cũ mơ hồ, tạo lần xác minh mới có mã riêng. Không suy ra thành công từ `Running`, thời gian chờ, checksum hoặc bộ đếm riêng lẻ.
- [ ] Đọc lại file và danh tính host trước khi xác nhận. Chỉ cập nhật `AppliedRevision`, số route và thời điểm nếu DB vẫn mong đúng revision và mã đang xử lý. Nếu có lệnh mới hơn, bỏ kết quả cũ và xử lý lệnh mới. Nếu ghi DB thất bại, tiếp tục xác minh. Trạng thái chưa rõ luôn buộc đối chiếu, kể cả khi digest đã lưu trùng bản mong muốn.

**Ví dụ** — Ở lần thử chuyển từ bản 4 sang 5, bộ đếm trước khi gửi tín hiệu là 2. Bản ghi `5 reloaded_total 2` vẫn phải ở `Verifying`. Chỉ khi nhận `5 reloaded_total 3` với đúng mã thao tác và các kiểm tra còn lại đều đạt mới được ghi `Synced`.

| Tình huống                                       | Hành động bắt buộc                                                                                                                                                                                                             |
| ------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Mất liên lạc sau khi thay file hoặc gửi tín hiệu | Hiển thị chờ xác minh. Khi kết nối lại, kiểm tra file và ACK trước khi gửi lại. Giới hạn số lần thử trong một đợt, tăng thời gian chờ giữa các đợt                                                                             |
| Vector từ chối bản mới                           | Giữ lỗi hiển thị. Khôi phục file có thể khởi động an toàn, xác minh lại bản còn quyền và giữ nguyên yêu cầu chưa đạt                                                                                                           |
| Dừng rule hoặc thu hồi quyền                     | Ưu tiên loại route, kể cả khi phần thêm mới có lỗi. Nếu host online và không xác nhận được bản an toàn, dừng collector, kiểm tra đã dừng và cảnh báo ảnh hưởng toàn host. Offline hiển thị `Pending stop` cho tới khi xác nhận |
| Đã gửi sự kiện vào buffer trước khi dừng         | Phân biệt ngừng thu sự kiện mới với số còn chờ giao. Giữ dữ liệu tách theo lần bật và đích, không tự phát lại sang đích khác                                                                                                   |

**Nghiệm thu bắt buộc** — Tái hiện A nhàn rỗi → bật B → ngắt sau khi host áp dụng B nhưng trước khi ghi DB → dừng về A. Gửi sự kiện đánh số sau khi xác nhận dừng. Không sự kiện mới nào thuộc rule đã dừng đến đích. Lặp lại với ACK cũ, ACK tới trễ, sai SHA, DB lỗi, restart, hai cập nhật liên tiếp và cấu hình không có log đầu vào.

## 11G.4 · Chuyển xuất liên tục của Docker Local

**Điểm sửa** — [log_fanout.go](../../api/http/handler/stacks/log_fanout.go), [log_s3.go](../../api/http/handler/stacks/log_s3.go), [log_retention.go](../../api/http/handler/stacks/log_retention.go), [bộ xử lý log](../../api/stacks/logexport/) và [Compose overlay](compose.log-export.yaml).

**Đề xuất chuyển từng host, do Global Admin khởi tạo.** Lần nâng cấp Portainer đầu tiên giữ cơ chế hiện tại. Màn hình kiểm tra trước khi chuyển liệt kê số rule, nguồn, đích, dung lượng, hàng đợi và mọi tính năng chưa tương thích. Nếu có vướng mắc, giữ nguyên host và nêu rõ cách xử lý.

| Hạng mục           | Điều kiện trước khi chuyển                                                                                                                                                                                                                                                                                      |
| ------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Đường dẫn Host     | Xác định thư mục thực trên Docker host từ cấu hình do người vận hành cấp. Trong Compose, `/var/lib/portainer-logs` là đường dẫn bên trong Portainer. Xác minh cùng thư mục, quyền ghi, cấu trúc `env-*/host-*/…/rule-*/v*/` và phân vùng giờ UTC trước khi gắn vào `/exports`                                   |
| Quota và retention | Vector ghi trực tiếp sẽ bỏ qua phép trừ ngân sách của Go. Đo trên thư mục chung, tạm dừng riêng route Host khi cạn quota và khôi phục khi đủ chỗ. Kiểm tra file đang ghi, symlink và file thủ công bằng chế độ xem trước. Nếu cần bảo vệ khi server offline, kiểm chứng giới hạn filesystem hoặc chờ worker 11H |
| S3                 | Xác minh IAM tại nơi Vector chạy, bucket, prefix và quyền ghi. Đối soát hàng đợi [disk buffer cũ](compose.log-buffer.yaml). Nếu chưa bảo toàn được độ bền hoặc còn dữ liệu chờ xử lý thì giữ Local hiện tại                                                                                                     |
| Loki               | Kiểm tra URL từ bên trong container, TLS, tenant, nhãn và datasource. Xử lý riêng loopback và `TokenFile` chỉ có trên server. Giữ nguyên liên kết cũ nếu chưa có phương thức cấp quyền phù hợp. Không sao chép token sang Agent                                                                                 |
| Filter và format   | Dùng chung bộ mẫu đối chiếu Go với VRL cho JSON, PostgreSQL, AND/OR, che dữ liệu nhạy cảm, JSONL/CSV/TSV và thời gian UTC. So sánh cả dòng được giữ lẫn dòng bị loại, kể cả trường hợp che giá trị nhưng giữ tên thuộc tính                                                                                     |

### Trình tự trên một host

1. **Chuẩn bị** — Ghi lại đăng ký, phiên bản, rule đang bật, các chính sách và đường dẫn. Khởi tạo collector nhàn rỗi, xác nhận bằng ACK. Kiểm tra cấu hình đích trong môi trường cô lập.
2. **Chuyển** — Lưu trạng thái đang chuyển trước khi dừng reader Go. Ngăn vòng lặp `desiredReaders` tạo lại reader. Chờ reader và writer cũ kết thúc, ghi mốc sự kiện cuối và xác minh quyền lần nữa. Áp dụng cấu hình mới, chờ ACK và đối soát sự kiện đầu ra trước khi chốt chế độ mới. Lệnh thu hồi có ưu tiên trong quá trình chuyển.
3. **Phục hồi** — Nếu mất điện hoặc hỏng DB giữa hai bước, kiểm tra bên nào đang thu trước khi tiếp tục. Khi quay lui, đưa collector về nhàn rỗi có ACK hoặc xác minh đã dừng, rồi mới khôi phục reader cũ cho các rule còn quyền. Nếu chưa xác minh được, giữ trạng thái chờ và cảnh báo. Không bật hai bên để thử.

**Nghiệm thu** — Đối chiếu ID sự kiện trước, trong và sau chuyển đổi. Báo số dòng thiếu, lặp và độ trễ. Không chấp nhận hai reader cùng ghi một route, lẫn environment, xuất tiếp sau thu hồi hoặc tự hạ mức bảo vệ dữ liệu. Kiểm tra riêng **Export now**, xem trước retention và tra cứu Grafana.

## 11G.5 · API và UI theo cùng trạng thái

**Điểm sửa** — [các route HTTP](../../api/http/handler/stacks/handler.go), [CollectorPanel](../../app/react/portainer/log-mappings/CollectorPanel.tsx), [LogMappingsView](../../app/react/portainer/log-mappings/LogMappingsView.tsx), [HostExport](../../app/react/portainer/log-mappings/HostExport.tsx) và [SearchExport](../../app/react/portainer/log-mappings/SearchExport.tsx).

- [x] Mở `/stacks/log-mappings/collector` cho Local đủ điều kiện. Tách loại kết nối khỏi chế độ xử lý. Dùng chung trạng thái trong `/runtime`, trang stack, container và danh sách environment. Giữ chức năng thủ công theo khả năng thực tế.
- [x] Giữ hợp đồng đọc cấu hình hiện hành. Với `track=true`, trả HTTP 202 cho yêu cầu đã lưu nhưng chờ áp dụng, kèm mã thao tác và revision để truy vấn. Lưu bản nháp không bật rule. Client cũ cần được kiểm tra khi thay đổi phản hồi. Cập nhật Swagger cho năm đường dẫn log mappings, chạy `make generate-api` và dùng SDK theo [CONTRIBUTING](../../CONTRIBUTING.md).
- [x] Thay **Sync and restart** bằng **Sync configuration**. Hiển thị phiên bản mong muốn/đã xác nhận, lần kiểm tra cuối, lỗi và thao tác phù hợp. Tách ba trạng thái hiển thị như bảng dưới. Không báo đã dừng chỉ vì `EnabledBy` về 0.
- [x] Cho Global Admin dừng rule mất nguồn ngay từ danh sách theo ID. Sau khi xác nhận dừng mới cho dọn rule. Liệt kê rule đang chặn gỡ collector. Kiểm tra người dùng giới hạn theo environment không thấy thông tin host ngoài quyền.

| Trạng thái | Ví dụ                                                      | Ý nghĩa khi có sự cố                                                           |
| ---------- | ---------------------------------------------------------- | ------------------------------------------------------------------------------ |
| Tiến trình | Running, Paused, Missing, Offline                          | Offline có thể vẫn thu log                                                     |
| Cấu hình   | Pending, Applying, Verifying, Synced, Pending stop, Failed | Bản áp dụng có thể cũ hơn bản đã lưu                                           |
| Giao nhận  | Unknown, Healthy, Buffering, Error                         | Chỉ báo Healthy khi có bằng chứng ở đích. Khi chưa có số liệu thì dùng Unknown |

**Nghiệm thu** — Tải lại trang trong lúc áp dụng, khi mất kết nối, khi lệnh cũ trả về muộn và khi Loki lỗi dù cấu hình đã đồng bộ. UI phải thể hiện đúng dữ liệu lưu bền, không hiện thông báo thành công sớm.

## 11G.6 · Kiểm thử, chạy thử và quyết định mở rộng

### Bộ kiểm thử

Mốc trước triển khai ngày 13/12 trên workspace với Vector 0.63.0 có 353 test và subtest Go đạt, 11 test UI đạt. `TestReviewLoki` được bỏ qua vì ghi vào Loki demo. Đây là kết quả của code hiện có. Kết quả 11G.6 ngày 14/12 gồm 509 test và subtest Go, 30 test UI, kiểm tra race trên ba package, go vet và cả hai cấu hình golangci-lint cho phần Go thay đổi. Các bài Docker chạy riêng. TestReviewLoki vẫn được bỏ qua để không ghi vào demo.

Chạy từ gốc repo với `TEST_VECTOR_BINARY` trỏ tới bản Vector 0.63.0 đã kiểm checksum. Giữ test handler stacks và endpoints trong [CI](../../.github/workflows/container-release.yml), bổ sung package logexport, nhóm giao diện log-mappings và bước cấp binary Vector đã ghim phiên bản. Ghi rõ các bài bị bỏ qua. Chạy riêng bài tích hợp dùng Docker và đích thử nghiệm cô lập.

```bash
CGO_ENABLED=0 go test -trimpath -mod=readonly -p 2 -count=1 -timeout=10m \
  ./api/stacks/logexport ./api/http/handler/stacks ./api/http/handler/endpoints
CGO_ENABLED=1 go test -race -count=1 -p 2 \
  ./api/stacks/logexport ./api/http/handler/stacks -run 'Collector|LogDrafts|ReplicaOverrides'
pnpm exec vitest run --maxWorkers=2 app/react/portainer/log-mappings
```

| Ca nghiệm thu       | Dữ liệu và thao tác                                                                                           | Bằng chứng cần lưu                                                                                                                                                                                                      |
| ------------------- | ------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 01 · Kết nối        | Một host Local và một host Agent trên hai daemon độc lập. Thêm ca hai endpoint trỏ cùng daemon                | Daemon ID, chủ đăng ký, container ID, phiên bản. Không cài trùng hay điều khiển chéo                                                                                                                                    |
| 02 · PostgreSQL     | App A và B định kỳ UPDATE/SELECT với mã truy vấn riêng. Chỉ xuất A sang Host JSONL và Loki                    | Khi ổn định, có đủ mã truy vấn A và không có B. File có `datetime`, `event_action`, `query_string`, `status`, `user`. Đối chiếu file, truy vấn Loki và dashboard [Grafana App A](observability/dashboard/pg-app-a.json) |
| 03 · Hot reload     | Đổi A → B, thử cấu hình lỗi, dừng tất cả, bật lại A khi vẫn có tải. Lặp lại khi nguồn im lặng                 | SHA, revision, ACK, bộ đếm, ID/PID, thời điểm khởi động và ID sự kiện. Không restart khi thay cấu hình hợp lệ                                                                                                           |
| 04 · Gián đoạn      | Ngắt sau từng bước ghi file, đổi tên, gửi tín hiệu, đọc ACK, ghi DB. Restart server, mất Agent, thu hồi quyền | Không `Synced` giả, không khôi phục rule đã thu hồi, tự đối chiếu sau kết nối lại                                                                                                                                       |
| 05 · Thay đổi nguồn | Docker 500, 404, thay replica, bản nháp service, 32 → 33 → 32 route, xóa stack và environment                 | Giữ route hợp lệ, đúng số replica, dọn được rule mất nguồn, không còn collector ngoài quản lý                                                                                                                           |
| 06 · Lưu trữ        | Cạn quota, retention preview, S3 thử nghiệm có hàng đợi, Loki chậm, đổi tenant và rollback Local              | Đối chiếu file, object, dòng nhận, trễ, lặp, mất và dung lượng. Không ghi nhầm đích hoặc xóa file đang dùng                                                                                                             |

### Trình tự đưa vào sử dụng

1. **Tích hợp cô lập** — Chạy 01–06, lưu kết quả theo phiên bản image và commit. Điều kiện đầu tiên để demo sau 11G.3 là ca 03 và 04 đạt qua cả hai kết nối. Kiểm tra thêm API, quyền và UI sau 11G.5.
2. **Review local** — Chạy bản đầy đủ trên hai daemon thử nghiệm, chuyển từng host, diễn tập quay lui một lần. Bàn giao ảnh trạng thái trước/sau, file mẫu, truy vấn Grafana, số sự kiện và các giới hạn còn lại. Dừng tại đây để review trước khi triển khai ngoài môi trường thử.
3. **Mở rộng sau review** — Theo [quy trình phát hành](RELEASE.md), thử một host ít rủi ro trước. Đối soát ít nhất một lần đổi file theo giờ UTC và một lần gián đoạn kết nối. Dừng mở rộng nếu có xác nhận sai, ghi trùng do hai luồng, sai đích, mất log chưa giải thích được hoặc suy giảm quota/retention. Quay lui theo 11G.4. Với Agent, xác minh lại bản an toàn còn quyền trước khi dùng lại cơ chế cũ.

### Đối chiếu các phát hiện review

| Nhóm                                                                         | Bước chịu trách nhiệm                                                                                  |
| ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| S1 dừng giả thành công, S2 xóa host, S3 lỗi Docker, S4 regex                 | 11G.1–11G.3, kiểm thử 03–05                                                                            |
| S5 nghẽn giữa đích, S6 nâng phiên bản                                        | 11G.6 đo tác động, 11G.1 tách nhận diện. 11H xử lý buffer và cách ly. 11J triển khai nâng/hạ phiên bản |
| S7 rule mất nguồn, S8 số replica, S9 vượt giới hạn                           | 11G.2 và 11G.5, kiểm thử 05                                                                            |
| T1 SDK, T2 khác biệt Go/VRL, T3 thiếu test, T4 handler quá nhiều trách nhiệm | Lần lượt 11G.5, 11G.4, test xuyên suốt và CI ở 11G.6, 11G.1                                            |

**Sau 11G** — [11H](LOG-VECTOR-11H.md) thử nghiệm retention và quota tại host, buffer và chính sách nghẽn từng đích. [11I](LOG-VECTOR-11I.md) bổ sung số liệu giao nhận, cảnh báo và chỉnh retention. [11J](LOG-VECTOR-11J.md) triển khai nâng và hạ phiên bản lúc bảo trì, kiểm thử tải và mất kết nối kéo dài trên hai Docker daemon cùng máy. Cần đối chiếu trên các máy tách biệt trước khi mở rộng. Chỉ xem xét Edge Agent và Elasticsearch sau khi các luồng hiện tại đã ổn định.

**Cập nhật sau 11J** — [11K](LOG-VECTOR-11K.md) bổ sung cấu hình S3, xử lý các lỗi đã rà soát và thử Edge đồng bộ có điều kiện. [Phase 12](LOG-ELASTICSEARCH.md) bổ sung Elasticsearch cho collector do Portainer quản lý. Các bước kiểm tra trên dịch vụ thật được nêu trong từng tài liệu.
