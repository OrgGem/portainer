# Log mappings cho Docker Standalone

Nếu đã có Vector trên host, xem [Kết nối External Vector](LOG-EXTERNAL-VECTOR.md) để dùng chung giao diện mapping và hot reload qua Agent.

Hỗ trợ xuất liên tục bằng Vector và xuất một lần vào Host hoặc [Amazon S3](LOG-S3.md). Để gửi tài liệu JSON có trường tùy chỉnh, xem [Elasticsearch qua Vector](LOG-ELASTICSEARCH.md). Tìm kiếm trực tiếp và xem log quanh một lần triển khai bằng [Loki và Grafana](observability/README.md). Download logs vẫn hoạt động như trước.

Xem [Đồng bộ log Host theo ngày](LOG-DAILY.md) để xuất file theo lịch, đặt tên và cấu hình trim trên Docker host của Managed Vector.

Nếu môi trường kết nối qua Portainer Agent, hãy [cài Vector trên host](LOG-AGENT.md) trước khi bật xuất liên tục. Các phần về binary trên server, Export now và retention Host bên dưới dành cho Docker Local dùng luồng mặc định. Máy Local mới cài collector dùng volume riêng như Agent. Máy đang xuất Host có thể [thử chuyển sang hot reload](LOG-AGENT.md#chuyển-local-đang-xuất-host-sang-vector) và giữ mount cũ, retention cùng Export now. Khi đối soát, đọc cả file giờ và file bù `HH.replay-<hash>.<codec>` trong cùng thư mục. Có thể chọn **Schedule return to built-in writer** khi Vector còn chạy để quay lại theo mốc đã xác minh.

## Tra cứu log đã thu thập

**Global Admin** có thể tra cứu các file xuất liên tục vào **Host** của Docker Local và Portainer Agent. Chọn **Log mappings → View logs** trên dòng quy tắc, hoặc **Container logs → Search archived logs**. Với một quy tắc phù hợp, lối vào từ container mở thẳng bộ lọc. Nếu có nhiều quy tắc, chọn đúng đích lưu. Để tìm log của container đã xóa, vào **Log mappings** và tìm theo stack hoặc nguồn cũ.

1. Chọn **Rule version**. Giao diện dùng đúng cấu trúc và đường dẫn của bản hiện tại hoặc bản ngay trước đó nếu còn cấu hình Host. Có thể xem khi đã tắt xuất log và khi container nguồn không còn. Hãy giữ lại rule nếu cần tra cứu. Xóa rule cũng bỏ thông tin để tìm file trong giao diện.
2. Chọn **Service** với rule cho cả stack. Có thể gõ tên service cũ. Chọn **Container** để lọc một replica. Nếu container đã bị xóa, thử tìm trên toàn service rồi chọn lại trong **Found in archived logs**, hoặc nhập ID đầy đủ qua **Enter archived ID**. Khi chỉ lưu tên, **Enter archived name** có thể trả cả những container cũ dùng lại tên đó.
3. Đặt **From** và **Until (exclusive)** theo múi giờ của trình duyệt. Thời điểm bắt đầu được tính, thời điểm kết thúc bị loại. Ví dụ, từ 09 giờ đến 10 giờ lấy đủ sự kiện trong giờ thứ 9. Có các lựa chọn nhanh từ 15 phút đến 24 giờ và **Yesterday**. Mỗi lần tìm tối đa 7 ngày ở bất cứ thời điểm nào còn file.
4. Lọc **Stream** khi có lưu trường này. Nhập một đoạn văn bản tối đa 256 byte để tìm trong nội dung và dòng đã xuất, không phân biệt hoa thường. Bỏ trống để lấy mọi dòng phù hợp. **Search logs** mới bắt đầu đọc. Có thể hủy bằng **Cancel**. Không có truy vấn định kỳ.
5. Chọn **Max lines** từ 50 đến 1.000, mặc định 200. Giao diện lấy các dòng mới nhất khớp bộ lọc. Có thể đổi thứ tự, xuống dòng và ẩn thời gian. Khi có trường `message`, mặc định xem nội dung gọn. Chọn **Raw lines** để xem JSONL, CSV hoặc TSV đã xuất. Dòng chỉ khớp ở metadata sẽ hiện toàn bộ để thấy vị trí khớp. **Copy** và **Download** dùng nội dung các dòng đang hiển thị theo thứ tự hiện tại.

### Chọn trường để tra cứu

- Với quy tắc Host mới, chọn **Container archive JSON** để lưu `timestamp`, `container_id`, `container_name`, `service`, `stream`, `level` và `message`. Trong trình chỉnh sửa, **Add search fields** bổ sung các trường tối thiểu còn thiếu, giữ tên và thứ tự cột đang dùng. Thực hiện quy trình lưu và bật lại rule như khi đổi format. Thao tác này chỉ ảnh hưởng dữ liệu mới.
- Đối với stack, nhiều replica có thể ghi cùng một file theo service. Khi thiếu ID và tên container, giao diện ghi rõ **Service-wide results**. Với container độc lập, ID nằm trong đường dẫn riêng của rule. Nếu không lưu thời gian Docker, kết quả bao phủ nguyên các giờ UTC giao với khoảng đã chọn và hiển thị khoảng giờ của từng dòng.
- Với **Raw text (.log)**, tìm trên cả dòng trong các file giờ UTC và file bù. Mỗi dòng hiển thị đúng nội dung đã lưu. Thời gian dựa trên giờ của file, kể cả khi nội dung có timestamp. Chỉ lọc được theo ID container với quy tắc dành cho container độc lập. Với stack, kết quả bao gồm các replica của service.
- Portainer đọc các trường theo nguồn thực của rule, kể cả khi đã đổi tên cột. Chỉ tìm được thông tin Vector đã giữ sau bước lọc, xử lý và ẩn dữ liệu. File bị xóa theo retention, các dòng chưa được ghi hoặc dữ liệu ở các phiên bản cũ hơn không xuất hiện. Không đọc bản sao đồng bộ phẳng theo ngày, tệp Export now, S3, Loki hoặc Elasticsearch. Với Loki vẫn có thể dùng liên kết Grafana.

### Phạm vi truy vấn và quyền

`POST /api/stacks/log-mappings/archive?environmentId=1` nhận JSON gồm `RuleID`, `RuleVersion`, `Service` (chuỗi rỗng cho container độc lập), `From`, `Until` theo RFC 3339, `Limit` và các bộ lọc tùy chọn `ContainerID` hoặc `ContainerName`, `Stream`, `Search`. Portainer xác định thư mục từ cấu hình đã lưu và xác minh host Docker, collector cùng mount. Đối với Managed Vector, Portainer tạo một container tạm với archive chỉ đọc, không khởi động container này và xóa sau truy vấn. Không cần nâng cấp Agent hay cài thêm image để tìm log.

Mỗi Portainer thực hiện tối đa 3 truy vấn đồng thời. Mỗi truy vấn giới hạn 128 MiB dữ liệu đọc, 20 giây xử lý và 14 giây cho Docker. **Partial scan** báo chỉ đọc được một phần. **Results truncated** báo kết quả bị giới hạn, gồm tối đa 16 KiB mỗi dòng và khoảng 2 MiB mỗi trang. Dòng không đọc được hoặc đang ghi dở được đếm riêng. Hãy thu hẹp khoảng thời gian nếu cần. Truy vấn không lưu log vào cơ sở dữ liệu. Kiểm tra thông tin nhạy cảm trước khi chia sẻ bản tải xuống.

## Tạo quy tắc đầu tiên

1. Trong môi trường Docker Local hoặc Agent, mở **Stacks → tên stack → Log export**. Chọn stack Compose do Portainer quản lý, kể cả stack từ Git.
2. Global admin mở **Define an environment destination**, nhập tên, chọn **Host** hoặc **S3** rồi nhấn **Add destination**. Tên được dùng chung trong environment. Chỉ nhập bí danh, không nhập khóa truy cập, bucket, đường dẫn tuyệt đối hoặc thông tin xác thực. Để dùng S3, Global Admin mở **Log mappings → S3 destinations** và liên kết bí danh với bucket đã cấp trong environment.
3. Chọn **New rule**, toàn stack hoặc một service, đích đã định nghĩa và đường dẫn tương đối như `payments/access`. Chọn luồng stdout, stderr hoặc cả hai.
4. Chọn mẫu. **Container archive JSON**, **Application JSON** và **Deployment JSON** dùng JSON Lines. **HTTP Access** và **Compact CSV** dùng CSV. **Tabular TSV** phân tách bằng tab. **Raw text** ghi từng dòng vào file `.log`. Có thể đổi định dạng độc lập với mẫu gốc.
5. Chọn **Input** phù hợp. Dùng **Paste logs** hoặc **Read recent logs** để tìm trường trên mẫu, chẳng hạn `app.http.status`. Có thể nhập đường dẫn thủ công.
6. Chỉnh tên, kiểu, mặc định, thứ tự và các cột được bật. Giá trị thiếu hoặc sai kiểu dùng mặc định, sau đó đến null trong JSON hoặc ô trống trong CSV/TSV. Bản xem trước CSV liên tục không có dòng tiêu đề. Kiểm tra lỗi ngay trong trình chỉnh sửa.
7. Dùng **Save as template** để tạo mẫu mới trong phạm vi nguồn nếu cần. **Save draft rule** ghi cấu hình riêng cho quy tắc. Muốn xuất thêm định dạng ở một đích khác, chọn **New rule** lần nữa.

Với [HAProxy](traffic/README.md), bật **Write JSON access logs** cho route và chọn **Configure Vector export**. Chọn stdout và mẫu **HAProxy access** để xuất IP, phương thức, đường dẫn, mã HTTP, số byte, thời gian xử lý và định danh backend. Sau khi thay cặp container, cần liên kết lại với ID proxy mới.

## Xem trước và chọn trường

- **Paste logs** xử lý trong trình duyệt. Dán một object JSON, nhiều dòng JSON hoặc mỗi sự kiện trên một dòng. Trình chỉnh sửa đọc tối đa 20 sự kiện đầu tiên và dùng metadata minh họa. **Use example** đưa trình chỉnh sửa về dữ liệu mẫu.
- Với quyền Global Admin, chọn replica rồi nhấn **Read recent logs**. Portainer xác minh nguồn Docker Local hoặc Agent, đọc một lần tối đa 20 dòng gần nhất theo **Stream** và hiển thị sự kiện mới nhất trước. Container TTY cần chọn cả hai luồng. Giới hạn mỗi lần đọc là 8 giây và 512 KiB. Bỏ qua sự kiện dài hơn 16 KiB. Mẫu có thể chứa dữ liệu riêng tư dù đã ẩn một số khóa nhạy cảm. Portainer không lưu giá trị mẫu trong rule hoặc template.
- Với **Plain text**, nếu phát hiện JSON hoặc access log, nhấn **Use json input** hoặc **Use access input** để chuyển bộ đọc. Với PostgreSQL, chọn **PostgreSQL jsonlog** trước khi đọc. Dùng **Event** để thử các dòng khác. Số dòng bị bỏ qua do định dạng, kích thước hoặc điều kiện PostgreSQL được hiển thị riêng.
- Trong **Detected fields**, tìm `ip`, chọn **+ Add** để thêm một trường hoặc **Add all shown** để thêm các trường đang hiển thị. Ví dụ `{"client":{"ip":"203.0.113.8"},"http":{"status":201}}` cho phép chọn `app.client.ip` thành `client_ip` và `app.http.status` thành `status`. Có thể sửa tên và kiểu dữ liệu. Thử đổi **Event** và kiểm tra **Sample output** trước khi lưu. Mỗi quy tắc tối đa 64 dòng cấu hình.
- **Nginx / Apache access** dành cho Host và S3. Mẫu hỗ trợ tiền tố Common và Combined với địa chỉ IPv4 hoặc IPv6, phương thức, đường dẫn, giao thức, mã HTTP và số byte. Trường `app.path` bỏ phần sau dấu hỏi, `message` để trống. Các dòng khác định dạng sẽ bị bỏ qua khi xuất. Với định dạng tùy chỉnh, có thể cấu hình ứng dụng hoặc proxy ghi JSON.
- IP lấy từ log. Nếu proxy là bên kết nối trực tiếp, hãy thiết lập proxy tin cậy ghi địa chỉ khách đã xác minh. Trường `X-Forwarded-For` có thể chứa nhiều giá trị do bên gọi cung cấp. Địa chỉ container không xác định được IP khách.

### Tách trường từ văn bản và ghi file .log

Chọn **Input → Plain text**, mở **Paste logs** và thử dòng sau. Để xuất văn bản với quy tắc mới, có thể chọn luôn mẫu **Raw text**. Khi đã cấu hình trường nguồn, chỉ cần đổi **Format** sang **Raw text (.log)** rồi chọn trường muốn ghi. Kiểm tra các trường đang bật sau khi đổi định dạng.

Nếu môi trường dùng [Logstore](LOG-VECTOR-11H.md) hoặc [Daily files](LOG-DAILY.md), hãy cập nhật worker tương ứng cùng phiên bản với Portainer trước khi xuất `.log`. Quy tắc hiện có và các file đã ghi giữ nguyên định dạng.

```text
[2026-04-05T12:15:18.456Z] [WARN] 203.0.113.9:80 user=app_a status=500 trace.id=abc-123 note="hello world"
```

- **Detected fields** nhận diện thời điểm đầu dòng (`app.timestamp`), mức log (`app.level` và `level`), địa chỉ IPv4 (`app.client_ip`) và các cặp `key=value`. Trường `timestamp` vẫn là thời gian Docker ghi nhận sự kiện. Chọn `app.status` và đặt kiểu `integer` nếu cần số trong JSON.
- Giá trị có khoảng trắng được đặt trong dấu nháy đơn hoặc kép. Ví dụ `app.note` có giá trị `hello world`. Dấu chấm và gạch ngang trong tên được đổi thành gạch dưới, ví dụ `trace.id` thành `app.trace_id`. Nếu trùng tên, cặp cuối được dùng.
- Với Host và S3, Portainer và Vector tách tối đa 64 cặp đầu tiên trên mỗi dòng dài tối đa 8 KiB. Dòng dài hơn vẫn có thể xuất bằng `message`, nhưng sẽ thiếu các trường được tách tự động. Các cặp có tên nhạy cảm bị bỏ qua. Khi ứng dụng ghi mật khẩu hoặc token, phần sau có thể bị che đến hết dòng.
- Để chỉ giữ log của ứng dụng A, thêm điều kiện `app.user` **Equals** `app_a`. Chọn **Raw text (.log)** và một trường kiểu `string`. Dùng `message` để ghi cả dòng hoặc `app.note` để ghi riêng `hello world`. Kiểm tra **Sample output** trước khi lưu. Đầu ra bỏ một cặp dấu ngoặc kép bao quanh giá trị, giữ dấu ở giữa và biểu diễn ký tự xuống dòng bằng `\r` hoặc `\n` để mỗi sự kiện chiếm một dòng.

## Lọc theo trường có cấu trúc

Trong **Log export → Archive export**, chọn đầu vào **Plain text**, **JSON**, **Nginx / Apache access** hoặc **PostgreSQL jsonlog**, sau đó nhấn **Add condition**. Mỗi quy tắc Host hoặc S3 hỗ trợ tối đa 8 điều kiện trong một nhóm. Chọn **All conditions (AND)** để bắt buộc mọi điều kiện hoặc **Any condition (OR)** để chấp nhận ít nhất một điều kiện. Xóa điều kiện cuối để bỏ bộ lọc. Nếu đang xuất liên tục, dừng, lưu rồi bật lại. **Save as template** chỉ lưu các trường đầu ra. Bộ lọc đi cùng phiên bản của quy tắc.

- Tên trường bắt đầu bằng `app.`, tối đa 5 cấp bên dưới, ví dụ `app.http.status`. Có thể lọc bằng một trường mà không ghi trường đó ra file. Áp dụng điều kiện trước khi gán giá trị mặc định và chọn cột. Thiếu trường, null, mảng hoặc object không khớp. Số và boolean được so sánh dưới dạng chuỗi.
- **Equals** so sánh toàn bộ giá trị. **Contains** tìm chuỗi con. **Regex** khớp một phần, dùng `^` và `$` để khớp toàn bộ. Các phép so sánh mặc định phân biệt chữ hoa và chữ thường. Giá trị dài từ 1 đến 256 byte, một dòng. Không dùng trường nhạy cảm hoặc đặt bí mật trong điều kiện. Giá trị điều kiện được lưu cùng quy tắc.
- **Sample output** kiểm tra Equals và Contains trong trình duyệt. Nếu kết quả phụ thuộc Regex, trang chỉ minh họa các trường đầu ra. Dùng cú pháp regex được cả Go và Vector hỗ trợ. Portainer kiểm tra bằng Go khi lưu và thử thêm bằng Vector khi máy chủ đã cấu hình Vector.
- Xuất liên tục và **Export now** dùng chung chương trình VRL cố định. Máy chủ gửi từng giá trị cần so sánh và điều kiện dưới dạng dữ liệu tới tiến trình Vector riêng. Tiến trình trả quyết định giữ hoặc loại. Các quy tắc liên tục dùng chung một tiến trình lọc, mỗi tác vụ thủ công có tiến trình lọc riêng. Cần Vector cho cả hai chế độ khi đã đặt điều kiện. Nếu bộ lọc lỗi, dòng chưa được kiểm tra sẽ không được xuất. Tác vụ thủ công báo lỗi. Quy tắc cũ không đặt điều kiện giữ nguyên cách xuất.
- **Filtered** đếm sự kiện bị loại theo điều kiện hoặc ngoài phạm vi bộ đọc PostgreSQL. **Skipped** đếm dòng bị bỏ do lỗi, ví dụ JSON sai cấu trúc. **Log mappings** cho biết số điều kiện và phép kết hợp. Mỗi quy tắc có bộ lọc riêng. Trong [Live log search](observability/README.md#lọc-log-trước-khi-gửi-đến-loki), có thể sao chép bộ lọc JSON và PostgreSQL từ bản lưu sang Loki. Thay đổi một quy tắc không sửa log Docker gốc hoặc các quy tắc khác.

### Ví dụ PostgreSQL dùng chung cho hai ứng dụng

PostgreSQL 15+ hỗ trợ `jsonlog`. Ví dụ đã kiểm tra với PostgreSQL 17, `logging_collector=on`, `log_destination=jsonlog`, `log_timezone=UTC`, thông điệp tiếng Anh, `log_min_error_statement=error` và `log_min_duration_statement=0` cho hai role thử nghiệm. Chỉ bật ghi câu SQL theo nhu cầu vì câu lệnh có thể chứa dữ liệu nhạy cảm và làm tăng dung lượng log.

PostgreSQL ghi JSON vào file nội bộ. Cần chuyển từng dòng JSON sang stdout hoặc stderr của service để Docker đọc được. Môi trường thử nghiệm dùng `tail -q -n 0 -f` với các file theo giờ được tạo sẵn ngay trong container PostgreSQL. Kiểm tra luân chuyển file và giới hạn lưu log nguồn trước khi áp dụng cho hệ thống thật. Portainer chỉ đọc Docker logs, không tự mở file bên trong volume PostgreSQL.

Chọn service `postgres`, stream `stdout`, đường dẫn tương đối `postgres/app-a` và template **PostgreSQL queries**. Kiểm tra đầu vào **PostgreSQL jsonlog**. Đặt bốn điều kiện **AND** dưới đây.

| Trường | Phép so sánh | Giá trị |
| --- | --- | --- |
| `app.user` | Equals | `app_a` |
| `app.application_name` | Equals | `app-a` |
| `app.dbname` | Equals | `review` |
| `app.event_action` | Regex | `^(SELECT\|UPDATE)$` |

Mỗi ứng dụng nên có role riêng vì client tự khai báo `application_name`. Mẫu tạo năm trường `datetime` (UTC), `event_action`, `query_string`, `status` và `user`. Câu lệnh hoàn tất có thông điệp `duration: … statement: …` hoặc `duration: … execute …: …` được đánh dấu `success`. Bản ghi `ERROR` kèm `statement` được đánh dấu `error`. Các bản ghi khác bị loại. Trạng thái chỉ mô tả câu lệnh. Giao dịch vẫn có thể rollback. Tham số bind không được ghép lại vào câu SQL.

## Tra cứu và thay đổi

- Mở **Log mappings** ở menu chung. Tìm theo stack, service, tên hoặc ID container, đích, mẫu và đường dẫn. Lọc theo environment, loại đích, định dạng và trạng thái. **Templates → Show rules** liệt kê các quy tắc theo mẫu gốc.
- Chọn tên nguồn để mở đúng quy tắc. Mở danh sách container để tới Logs hoặc lọc các quy tắc của từng replica. Từ **Containers → Logs → Log export mappings**, container Compose dẫn về các quy tắc hiệu lực, container độc lập có trình chỉnh sửa riêng.
- Mỗi cặp nguồn và service chỉ có một quy tắc cho mỗi đích. Service cụ thể được ưu tiên hơn toàn stack trên cùng đích. Số container duy nhất tính sau bước lọc, mỗi trang có tối đa 25 quy tắc.
- **Source unavailable** cho biết mọi replica phù hợp đều đang dừng. **Mapping outdated** cho biết ID container đang chạy khác với danh sách Vector đã xác nhận lần cuối. Kiểm tra đồng bộ và giới hạn số luồng. Khi deploy lại service, Portainer đối soát replica của cùng stack. Quy tắc cho container độc lập gắn với ID, cần chọn lại nếu tạo container mới cùng tên.
- **Load previous version** nạp cấu hình liền trước để xem và chỉnh. Nhấn **Save draft rule** để ghi thành phiên bản tiếp theo. Khi gặp xung đột do cấu hình environment đã thay đổi, sao chép phần đang sửa trước khi tải lại. **Delete rule** cần xác nhận và xóa cả bản liền trước.

Global Admin và Environment Admin trong phạm vi được cấp có thể quản lý bản nháp. Chỉ Global Admin tạo đích và kích hoạt xuất log.

## Phase 7B · Ghi file trên Docker host

Chỉ Global Admin có thể bật, dừng và chạy **Export now**. Quy tắc mới mặc định là bản nháp. Chế độ xuất liên tục của một service được ưu tiên hơn quy tắc toàn stack trên cùng đích khi service đã bật. Export now theo quy tắc toàn stack loại các service đã có quy tắc riêng trên cùng đích, kể cả bản nháp. Một container có thể được xuất song song tới nhiều đích Host.

### Cấu hình máy chạy Portainer

Dành riêng một thư mục trống trên Linux cho log, quyền `0700`, do tài khoản chạy Portainer sở hữu. Không dùng chung với dữ liệu ứng dụng, DB, thư mục backup hay thư mục cho người dùng khác ghi. Đặt giới hạn dung lượng ở filesystem và có chính sách lưu trữ riêng. Kiểm tra đường dẫn và dung lượng trước khi bật.

- Khi chạy binary, đặt `PORTAINER_LOG_EXPORT_ROOT` là đường dẫn tuyệt đối đến thư mục này. Đặt `PORTAINER_VECTOR_BINARY` là đường dẫn tuyệt đối tới file thực thi Vector tin cậy. Đã thử bản Linux x86_64 musl 0.63.0. Đối chiếu mã SHA-256 với [bản phát hành](https://github.com/vectordotdev/vector/releases/tag/v0.63.0). Bản thực thi cần khớp kiến trúc và môi trường chạy.
- Khi chạy Compose, dùng thêm [compose.log-export.yaml](compose.log-export.yaml) với `LOG_EXPORT_HOST_ROOT` và `LOG_EXPORT_VECTOR_BIN` trên máy Docker. Overlay mount thư mục ghi vào `/var/lib/portainer-logs` và binary chỉ đọc vào `/opt/portainer-vector`. Kiểm tra cấu hình bằng `docker compose -f deploy/standalone/compose.yaml -f deploy/standalone/compose.log-export.yaml config -q` cùng các biến môi trường của bản triển khai. Cần áp dụng overlay khi khởi chạy Portainer. Không cần thay đổi Compose của ứng dụng.
- Khi bỏ cấu hình root, các quy tắc vẫn lưu trong DB, collector và tác vụ ghi không chạy. Khi có root hợp lệ nhưng thiếu binary, Export now vẫn dùng được.

### Xuất liên tục

1. Tạo hoặc chọn quy tắc **Host**, lưu cấu hình và nhấn **Start continuous export**. Đóng trình duyệt vẫn tiếp tục ghi. Trạng thái bật được lưu qua lần khởi động lại Portainer. Khi cần chỉnh cột hoặc đường dẫn, dừng trước bằng **Stop continuous export** rồi lưu và bật lại.
2. Xem trạng thái Vector, số luồng đọc, số bản ghi chuyển sang Vector, số bị loại và đường dẫn tương đối gần nhất. **Enabled** cho biết cấu hình đã bật. Kiểm tra cả số reader và file trên đĩa. Bộ đếm trong bộ nhớ chỉ thể hiện dữ liệu đã chuyển cho Vector. Khi Vector hoặc Docker lỗi có thể mất hoặc trùng dòng. Không có cơ chế đọc bù bắt buộc sau gián đoạn.
3. Portainer kiểm tra quyền người bật và danh sách nguồn theo chu kỳ 5 giây, đọc theo ID Docker thực bằng API logs, xử lý kiểu, chọn trường rồi chuyển sang một tiến trình Vector qua stdin. Vector ghi file theo giờ UTC. Vector chạy cùng tài khoản hệ điều hành với Portainer và không cần sử dụng Docker socket. Một quy tắc trên một replica dùng một reader. Tối đa 32 reader trong một tiến trình Portainer.
4. Tên file dạng `env-<id>/host-<destination-id>/stack-<id>/<path>/<service>/rule-<uuid>/v<version>/YYYY/MM/DD/HH.jsonl`. Với container độc lập, thay thư mục stack bằng `container-<full-id>` và bỏ cấp service. Mỗi đích có một thư mục riêng. Đổi schema sang phiên bản quy tắc mới để tách file cũ.

### Xuất một lần

Chọn quy tắc Host đã lưu, mở **Export now**, chọn replica và thời gian theo múi giờ trình duyệt. Bỏ trống thời điểm kết thúc để dùng thời điểm hiện tại. Chọn tiêu đề CSV/TSV hoặc mảng JSON nếu cần. Tác vụ xử lý ở backend, file được công bố tại `manual/<job-id>.<extension>` sau khi ghi xong. Trạng thái tác vụ cuối hiển thị theo quy tắc cho đến khi khởi động lại. Chỉ đọc được lịch sử Docker còn giữ. Khoảng thời gian gồm mốc bắt đầu và loại mốc kết thúc. Tối đa 24 giờ, 64 MiB, 2 phút, 2 tác vụ cùng lúc, 1 tác vụ trên mỗi quy tắc.

## Retention cho file Host

Mặc định **Automatic cleanup off** với cả đích cũ và đích mới. Việc Vector đổi file mỗi giờ UTC chỉ chia file. Portainer quản lý thời hạn giữ file đã xuất bằng tác vụ nền độc lập.

1. Đăng nhập bằng Global Admin, mở **Log mappings → Retention**. Chọn **Retention environment** và **Host destination**. Kiểm tra dung lượng còn lại. Chính sách dùng chung cho mọi stack, service, container và mọi phiên bản quy tắc tại đích này, kể cả file của quy tắc đã xóa. Nếu cần giữ log thanh toán 30 ngày và log thử nghiệm 3 ngày, tạo hai đích Host rồi chọn đích tương ứng trong **Stack → Log export**. Đổi đường dẫn con không tách chính sách.
2. Nhập số ngày cho **Continuous export** và **Export now**. Gợi ý ban đầu là 14 ngày cho log liên tục và 7 ngày cho file xuất thủ công. Chọn từ 1 đến 3650 ngày. Đặt riêng một ô bằng `0` để giữ loại đó vô thời hạn. Muốn giữ cả hai loại, chọn **Disable cleanup** nếu chính sách đang bật.
3. Nhấn **Preview cleanup** để ước tính số file và dung lượng đủ điều kiện tại thời điểm kiểm tra. Bước này chỉ đọc. Kiểm tra phạm vi, sao lưu dữ liệu cần giữ và xác nhận xóa vĩnh viễn trước khi nhấn **Enable automatic cleanup** hoặc **Update policy**. Sau khi sửa số ngày hoặc đổi đích, cần xem trước lại. Rút ngắn thời hạn có thể khiến file cũ đến hạn ngay ở lần quét tiếp theo.
4. Portainer kiểm tra khi khởi động và mỗi 15 phút. **Refresh status** hiển thị lần quét gần nhất trong phiên chạy, số file đã xóa và lỗi nếu có. Chính sách được lưu trong DB qua các lần khởi động. Nếu tài khoản phê duyệt mất quyền Global Admin, tác vụ tạm dừng. Global Admin còn quyền có thể xem trước và lưu lại chính sách. **Disable cleanup** ngừng các lần dọn tiếp theo và không phục hồi file đã xóa.

Một ngày tương ứng 24 giờ. File liên tục phải qua đủ thời hạn kể từ cả cuối giờ UTC trên đường dẫn và lần sửa cuối. Ví dụ, với 14 ngày, file giờ 10 UTC ngày 1/6 sớm nhất đến hạn lúc 11 UTC ngày 15/6. Nếu ghi thêm lúc 13 UTC ngày 1/6, mốc chuyển thành 13 UTC ngày 15/6. File **Export now** tính từ lần sửa cuối của file đã xuất, kể cả khi dữ liệu bên trong thuộc ngày cũ hơn. Portainer chỉ dọn file thông thường đúng cấu trúc xuất trong thư mục của đích, bỏ qua đường dẫn vừa gửi tới Vector, symlink, file tạm và thư mục.

### Mẫu thời hạn lưu

Chọn **Retention preset** để điền sẵn hai ô, rồi điều chỉnh theo nhu cầu. Chọn mẫu không tự lưu hoặc bật dọn file.

| Mẫu | Liên tục | Export now |
|---|---:|---:|
| Development | 3 ngày | 1 ngày |
| Staging | 7 ngày | 3 ngày |
| Standard | 14 ngày | 7 ngày |
| Production | 30 ngày | 7 ngày |
| Audit | 90 ngày | 30 ngày |

Các mẫu là gợi ý vận hành. Đối chiếu quy định lưu trữ và nhu cầu điều tra trước khi áp dụng.

### Dự trù dung lượng

Giới hạn mềm mặc định **1024 MiB** dùng chung cho toàn bộ thư mục xuất, gồm mọi environment và mọi đích Host. Khi cần đổi, đặt số nguyên dương `LOG_EXPORT_MAX_MIB=2048` trong môi trường của Docker Compose có overlay bên trên, hoặc `PORTAINER_LOG_EXPORT_MAX_MIB=2048` khi chạy binary. Tạo lại container Portainer với cấu hình mới hoặc khởi động lại binary. Đặt giới hạn cứng ở filesystem nếu cần đảm bảo dung lượng cho ứng dụng khác.

- Đo tổng MiB xuất mỗi ngày trên từng đích. Nhân với số ngày giữ tương ứng rồi cộng dung lượng của các bản xuất thủ công dự kiến còn lại. Cộng dự phòng cho giờ cao điểm, file đang ghi và thời gian chờ đến lần dọn tiếp theo. Nếu có loại giữ vô thời hạn, cần kế hoạch lưu trữ riêng.
- Ví dụ, 100 MiB/ngày × 14 ngày cộng 100 MiB xuất thủ công, thêm 30% dự phòng là 1950 MiB. Có thể bắt đầu ở 2048 MiB nếu đĩa còn đủ chỗ. 1024 MiB sẽ thiếu cho tải này.
- Dung lượng được đo lại mỗi phút và sau khi dọn. Khi hết quota, Portainer tạm ngừng ghi và vẫn dọn file đến hạn. File còn hạn được giữ nguyên. Khi có chỗ trống, luồng liên tục có thể chạy lại. Có thể mất log trong thời gian tạm dừng. Nếu chưa có file đến hạn, tăng dung lượng hoặc lưu trữ file đã đóng theo quy trình vận hành.

### Log nguồn Docker và S3

Retention Host không thay đổi lịch sử **Containers → Logs**. Để giới hạn log nguồn theo dung lượng, cấu hình riêng trên từng service trong Compose ứng dụng. Ví dụ sau dùng driver `local` với tối đa 5 file, mỗi file 20 MB trước nén.

```yaml
services:
  app:
    logging:
      driver: local
      options:
        max-size: "20m"
        max-file: "5"
```

Áp dụng khi tạo lại container. Kiểm tra công cụ thu log hiện có trước khi đổi driver. Chọn dung lượng theo tốc độ log để Docker còn giữ đủ lịch sử cho **Export now**. Giới hạn dung lượng không bảo đảm đủ số ngày.

Với [S3 Lifecycle](LOG-S3.md#retention-và-phiên-bản-object), đặt chính sách riêng theo prefix trong AWS. Mở **Log mappings → S3 destinations → Check Lifecycle** để đọc thời hạn, versioning và Object Lock. Portainer không tự thay đổi Lifecycle hoặc xóa object.

## Giới hạn vận hành

- Hỗ trợ Docker local Unix socket và stack Compose do Portainer quản lý. Kiểm tra lại project, service, đường dẫn file Compose chính, ID container và ID vòng đời stack. Không thu thập service chỉ khai báo trong file phụ. Container độc lập bị thay thế cần quy tắc mới. Đặt label `io.portainer.log-export.exclude=true` để loại nguồn khỏi xuất. Nguồn TTY yêu cầu chọn cả hai stream. Driver phải hỗ trợ đọc qua Docker API.
- Chọn thư mục mới trống khi triển khai lần đầu. Không dùng symlink. Không chỉnh file cấu hình Vector do Portainer tạo trong thư mục này.
- Đầu vào JSON sai cấu trúc bị loại và đếm. Nội dung văn bản có thể chứa dữ liệu nhạy cảm. Bộ lọc che một số tên trường phổ biến và các cặp khóa/giá trị như password, token, authorization. Không thể nhận diện mọi bí mật tự do. Chỉ chọn trường cần thiết. Khi dùng JSON, ưu tiên `app.*` với tên cụ thể, tránh xuất cả thông điệp. Trong CSV và TSV, ô văn bản có thể bị hiểu thành công thức bảng tính được thêm dấu nháy đơn.
- Không có dữ liệu đảm bảo giao nhận chính xác một lần. Chưa có giám sát từ xa hoặc đồng bộ lịch sử. Giới hạn từng dòng đầu vào 256 KiB. Đường dẫn kết quả luôn tương đối so với thư mục host.
