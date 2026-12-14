# 11K · S3 và vận hành Vector trên Docker Standalone

## Thiết lập S3 theo environment

Khai báo trên Portainer Server. Thay ID và bucket bằng giá trị của hệ thống. Với Compose cơ sở, đặt các biến sau trong file môi trường.

```dotenv
PORTAINER_VECTOR_HOT_RELOAD=2
PORTAINER_LOG_EXPORT_S3_TARGETS='[{"EnvironmentID":2,"Name":"Archive","Region":"ap-southeast-1","Bucket":"company-app-logs","Prefix":"prod/logs","BatchSeconds":30,"BatchMiB":5}]'
```

Nếu dùng [overlay cho Local](compose.log-export.yaml), biến đầu vào danh sách là `LOG_EXPORT_S3_TARGETS`. Xem [hướng dẫn S3](LOG-S3.md) về IAM, định dạng và cấp quyền cho luồng Local tích hợp sẵn. Với collector do Portainer quản lý, Vector trên Docker host cần lấy được IAM role của chính host. Thử quyền ghi vào prefix đã duyệt từ host đó. Tránh đặt access key vào stack, rule hay URL.

1. Khởi động lại Server để đọc danh sách. Vào **Log mappings → Collectors**, chọn đúng environment. Cài Vector hoặc đồng bộ collector đã đăng ký theo [quy trình Local và Agent](LOG-AGENT.md). Với Local đang ghi Host, đọc kỹ điều kiện chuyển đổi trước khi thao tác.
2. Tạo bí danh S3 tại stack hoặc container. Mở **Log mappings → S3 destinations**, chọn environment, liên kết bí danh với bucket đã duyệt và kiểm tra prefix.
3. Tại **Log export**, chọn đích, nhập đường dẫn tương đối và chọn các trường JSONL hoặc CSV. Để tách App A trên PostgreSQL, chọn parser PostgreSQL jsonlog và đặt điều kiện theo tên ứng dụng hoặc role thực tế. Kiểm tra dữ liệu mẫu có trường đó. Lưu và bật xuất liên tục.
4. Chờ `Synced`, sau đó tạo hai sự kiện thử phân biệt được của A và B. Giải nén object dưới `prod/logs/env-2/s3-<destination-id>/continuous/` và đối chiếu ID. Khi thử bộ lọc App A, kiểm tra cả sự vắng mặt của B. Mở **View delivery and retention** để kiểm tra Sent, Buffered, lỗi và số dòng bị loại.
5. Trong **Draft S3 Lifecycle rules**, nhập số ngày từ 1 đến 3650. Xem JSON cho nhánh `continuous/` và, khi dùng Local tích hợp sẵn, nhánh `manual/`. Quản trị viên AWS cần ghép với các rule hiện có, kiểm tra versioning, phiên bản cũ, Object Lock và chính sách bucket trước khi áp dụng. Portainer chỉ tạo bản nháp. Không thay toàn bộ Lifecycle bằng bản nháp này.

`BatchSeconds` nhận 1–300 giây, mặc định 300. `BatchMiB` nhận 1–10 MiB, mặc định 10. Bỏ trống trường hoặc đặt 0 dùng mặc định. Đây là ngưỡng gom lô trước nén. Thời gian thực nhận phụ thuộc tải và retry. Thay ngưỡng giữ nguyên liên kết đích. Sau khi Server đọc lại cấu hình, đồng bộ collector và kiểm tra một object mới. Thay bucket, tên, region hoặc prefix cần liên kết lại. Một mục không hợp lệ làm vô hiệu hóa danh sách S3.

## Kiểm tra vận hành

- Chỉ lệnh dừng có thể được xác nhận qua trạng thái tạm dừng toàn bộ collector. Lệnh bật phải có bằng chứng áp dụng đúng yêu cầu. `Synced` xác nhận cấu hình. Dùng ID sự kiện để xác nhận giao nhận.
- Khi trả luồng về Local, giữ nguyên đăng ký đến khi tất cả luồng Docker cần thiết mở được. Nếu lỗi, kiểm tra Docker và đồng bộ lại. Đối soát lịch sử theo [hướng dẫn chuyển đổi](LOG-AGENT.md).
- Khi Buffered còn sự kiện qua hai mẫu và Sent đứng yên, xem log Vector và trạng thái đích, kể cả khi chỉ còn một sự kiện. Chờ hết khoảng gom lô và retry. Tránh đổi phiên bản khi hàng đợi chưa hết. Kiểm tra lại ID sau khi thay replica. Giữ lịch sử log Docker đủ dài để Vector đọc kịp.
- Xem [retention](LOG-VECTOR-11I.md) và [nâng, hạ phiên bản](LOG-VECTOR-11J.md). Chạy `python3 deploy/standalone/tests/vector_versions.py` khi thay phiên bản để kiểm tra sự thống nhất giữa backend, UI, worker và CI.

## Thử Edge Agent đồng bộ

Chỉ bật trên Docker Standalone Linux đã đăng ký Edge ID, với chế độ đồng bộ. Thêm ID vào cả `PORTAINER_VECTOR_EDGE` và `PORTAINER_VECTOR_HOT_RELOAD` trên Server. Đợi tunnel sẵn sàng trước khi cài. Edge dùng vòng đồng bộ riêng. Khi mất kết nối, Vector tiếp tục chạy cấu hình đã xác nhận. Chờ ACK khi kết nối phục hồi. Dừng rule và gỡ collector trước khi rút ID. Edge Async chưa được hỗ trợ.

Bài thử nội bộ dùng Agent thật với địa chỉ tunnel thay thế. Cần xác minh check-in, thiết lập tunnel và phục hồi trên Edge thật trước khi mở rộng. [Phase 12](LOG-ELASTICSEARCH.md) mô tả đích Elasticsearch.
