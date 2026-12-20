# Đồng bộ log Host theo ngày

Global Admin có thể tạo một file phẳng cho mỗi ngày từ archive giờ của một quy tắc **Host** đã lưu. Ví dụ, quy tắc PostgreSQL đã lọc App A sẽ tạo `/srv/portainer/logs/daily/postgres_app_a_20261215.jsonl`. Worker đọc bản ghi đã qua bộ lọc và mapping. Nó không lọc lại các bản ghi cũ hay đọc lại stdout của container.

Phạm vi gồm Docker Standalone trên Linux dùng [Managed Vector](LOG-AGENT.md) qua Docker Local hoặc Portainer Agent thường. Mỗi lịch chạy trên chính Docker host của collector, độc lập với kết nối Portainer. Phiên bản này chưa hỗ trợ Edge Agent, luồng Local cũ, S3, Loki và Elasticsearch làm nguồn.

## Chuẩn bị trên từng Docker host

1. Mở **Stacks → tên stack → Log export** hoặc trình sửa quy tắc trong **Log mappings**. Chọn một quy tắc Host đã lưu và mở **Daily files**. Với quy tắc bao phủ nhiều service, chọn một **Archive service**. Mỗi quy tắc có một lịch, gắn với đúng service và phiên bản quy tắc.
2. Xem UID của worker trong phần **Daily directory on Docker host**. UID mặc định là `0`. Nếu archive được ghi bởi Logstore, UID là `65532`. Với Docker rootless hoặc user namespace, dùng UID tương ứng trên host. Tạo thư mục riêng trên host chạy Docker, kể cả khi Portainer Server chạy ở máy khác. Ví dụ sau áp dụng cho thư mục mới, Docker rootful và UID `0`.

```sh
sudo install -d -m 0700 -o 0 -g 0 /srv/portainer/logs/daily
```

3. Thư mục cần trống khi dùng lần đầu, nằm ngoài archive gốc, hỗ trợ khóa thư mục và đổi tên nguyên tử. Nên đặt quota hoặc dùng filesystem riêng, có chỗ cho file tạm bằng một ngày dữ liệu. Docker chỉ gắn archive vào `/archive` ở chế độ đọc và thư mục đích vào `/daily` để ghi. Worker không có mạng hay Docker socket. Thư mục `.portainer-logsync` chứa thông tin đối soát, cần giữ nguyên.
4. Image phát hành có tên theo mẫu `<server-image>-logsync:<version>`. Khi tự build, chạy tại thư mục gốc repo. Cài image trên từng Docker host hoặc đưa lên registry mà các host truy cập được. Nếu dùng tên khác, cấu hình biến `PORTAINER_LOG_SYNC_IMAGE` của **Portainer Server** trước khi bật lịch.

```sh
docker build -f deploy/standalone/logsync/Dockerfile -t orggem/portainer-logsync:local .
```

## Cấu hình mẫu

| Trường | Giá trị mẫu |
| --- | --- |
| Daily directory on Docker host | `/srv/portainer/logs/daily` |
| Filename pattern including extension | `postgres_app_a_{YYYYMMDD}.{ext}` |
| Timezone | `Asia/Ho_Chi_Minh` |
| Sync frequency | `Daily` |
| Local run time | `00:15` |
| Trim start | `Spaces only` |
| Trim end | `Custom characters` với một dấu cách và `!` nếu dùng file văn bản |

- Tên phải chứa `{YYYYMMDD}` hoặc cả ba token `{YYYY}`, `{MM}`, `{DD}`, không phân biệt hoa thường. Có thể dùng `app_{DD}-{MM}-{YYYY}.log`, `app_{YYYYMMDD}.txt` hoặc `app_{YYYYMMDD}`. Tên sau khi thay token tối đa 160 ký tự, bắt đầu bằng chữ hoặc số ASCII, cho phép thêm `_`, `-` và `.`. Không dùng đường dẫn hoặc `..`.
- `{ext}` lấy đuôi `jsonl`, `csv`, `tsv` hoặc `log` từ archive. Để xuất văn bản thuần, chọn **Raw text (.log)** trong quy tắc Host, bật một trường chuỗi như `message` và dùng tên `app_{YYYYMMDD}.{ext}`. Worker giữ nguyên dấu nháy còn lại trong file `.log`, trừ khi bạn cấu hình trim.
- Với archive CSV hoặc TSV cũ, đặt tên đích `app_{YYYYMMDD}.log` để lấy nội dung bản ghi một cột. Worker bỏ đúng lớp nháy bao của CSV/TSV và giải mã dấu nháy kép trước khi trim. Ví dụ `"status=200, user=""app_a"""` trở thành `status=200, user="app_a"`. Bản ghi nhiều cột và JSONL giữ nguyên cách mã hóa. Các đuôi khác như `.txt` giữ nguyên cách mã hóa cho mọi nguồn.
- Các đuôi `.csv`, `.tsv`, `.jsonl` phải khớp codec nguồn. Nếu trim làm hỏng cú pháp bản ghi có đuôi cấu trúc, worker dừng và giữ file cũ.
- **Trim start** và **Trim end** độc lập. **Keep unchanged** giữ nguyên, **Spaces only** bỏ dấu cách thông thường, **Whitespace** bỏ khoảng trắng Unicode gồm cả tab. **Custom characters** nhận một tập ký tự thực, không dùng regex. Worker bỏ liên tiếp từng ký tự thuộc tập ở đúng đầu đã chọn. Khoảng trắng ở giữa được giữ nguyên. Ví dụ với file `.log`, nhập ` [` ở đầu và ` ]!` ở cuối sẽ biến `  [[order 42]]!!  ` thành `order 42`. Dấu cách trong hai tập cũng được tính.
- Trim áp dụng cho cả bản ghi, không thay đổi từng trường như `query_string`. Với JSONL hoặc CSV nhiều trường, dùng mapping để thay đổi giá trị trường. CSV/TSV có thể có dòng mới bên trong dấu nháy. Giới hạn mỗi bản ghi là 4 MiB. File đầu ra dùng LF và không tự thêm header.

## Chạy và đối soát

1. Chọn ngày rồi dùng **Preview output** để xem tên file, cửa sổ UTC và kết quả trim một dòng mẫu. Chỉ dùng dữ liệu không nhạy cảm. Preview dùng mẫu nhập vào, không đọc nội dung archive. Mẫu không đi vào cấu hình worker.
2. Chọn **Sync now** để dựng một ngày còn archive. Có thể chạy lại sau khi log muộn đến. **Enable schedule** kiểm tra mount và khởi động worker. **Refresh schedule** hiển thị trạng thái và báo cáo gần nhất. `Started` chỉ xác nhận lệnh khởi động, `Published` xác nhận đã ghi file. `Unchanged` cho biết file đã khớp, `No data` nghĩa là không tìm thấy phân vùng phù hợp.
3. Lịch ngày xử lý hai ngày đã kết thúc trước mốc chạy gần nhất. Các lịch 15 phút, một giờ hoặc sáu giờ xử lý cả hôm nay và hai ngày trước. Worker kiểm tra kỳ gần nhất ngay khi khởi động và thử lại sau 5 phút nếu có lỗi. File hôm nay là ảnh chụp tạm thời với cùng tên, có thể thay đổi ở kỳ sau. Dùng lịch ngày nếu bên nhận chỉ muốn đọc ngày đã kết thúc.
4. Ngày lấy theo phân vùng giờ UTC của archive. Ví dụ ngày 15/12/2026 ở Việt Nam bắt đầu lúc 17 giờ UTC ngày 14/12 và kết thúc ngay trước 17 giờ UTC ngày 15/12. Worker đọc file giờ và segment `.replay-…` đã hoàn tất theo thứ tự tên, bỏ qua bản xuất thủ công và file tạm. Các dòng trùng hợp lệ vẫn được giữ.
5. Mỗi lần thay file, worker kiểm tra nguồn và checksum, ghi file tạm rồi đổi tên nguyên tử. Ứng dụng đọc cần mở lại theo tên file sau khi thay thế. File đã bị sửa ngoài Portainer, file của nguồn khác hoặc archive bị thu nhỏ hay mất phân vùng đã ghi nhận sẽ báo xung đột. Nếu archive đã hết hạn trước lần đồng bộ đầu tiên, không thể xác nhận dữ liệu đầy đủ. Đặt retention archive đủ dài cho thời gian chốt ngày và xử lý sự cố.
6. Dùng **Disable schedule** tại quy tắc hoặc **Log mappings → Collectors → Scheduled daily files** trước khi đổi cấu hình hoặc gỡ collector. Khi đổi phiên bản quy tắc, dùng tên mới để tránh trộn dữ liệu. Dừng Vector không dừng lịch đọc archive. File ngày đã tạo không tự bị xóa. Quản lý dung lượng riêng cho thư mục đích.
