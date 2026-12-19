#!/usr/bin/env bash

# https://samsung-flow.en.uptodown.com/windows/download/1191677359
FILE_NAME="samsung-flow-4-9-1902-0.msixbundle"
SHA256="86e60f86eaa70ffccd8a1e1f2663d95034b6b95e69ba7eb47ee5ebe9c07d94fc"
wget 'https://dw.uptodown.net/dwn/3dnJV8twYD87JD9bU900LhYmGnnrSDp9lxT-2t7GTHOl1d6p8MUztw228NpY9ci9MQHb0gYhk6v1OQdgCO530RYTXmTWqNC7-P2AobHZeSaTuvvsx-DZf9eeahDFIbSn/oFiDAR8nx3Pi-GTqzLW0QdHljU22W7zJs_p757c-G-eObYCRil23fJKK2HJlXCPEN1RCIhBlcWgfu4OcrcZ-pu8qmisdpY_NG7e3Xiwvuctw_S9IZ_hpOhoe0zrG_xpJ/lXa1o0UGQ2ORL-0d48_GIPwBIZv_QjPS_jfNv_XUI77aqjQ-kedEweexqZm-qGp9puaYaR-Mff3AhSNJTb1wuIbnGC-dJ58oud6R2F-CXU3u5zmFl2yTrl6m-DUq8X-p/gdk0uZbcemDhbwHy8cbMzh7zorIg3P1BACrK5_9hQCk=/samsung-flow-4-9-1902-0.msixbundle'
echo "${SHA256}" "${FILE_NAME}" | sha256sum --check

# https://samsung-flow.en.uptodown.com/windows/download/1114317854
FILE_NAME="samsung-flow-4-9-1704-0.appxbundle"
SHA256="d4b82899414cd09f756b3ca62e4269abfc513deeaf19d60c8ee3ce307fb9035a"
wget 'https://dw.uptodown.net/dwn/3dnJV8twYD87JD9bU900LhYmGnnrSDp9lxT-2t7GTHOVuOCI2LvUEQs5JB3IodMweMA-MfYFP5PgSLM9PyS_VsVl-PQAwDxwJiQKrmfmAXhNjznjdIMdN1fUkG58lVoh/szJ_loTehEyx55uOkYSHplQh9jEgg_Yl8sgqmS3MgAGR3p1DKkw9cPEY7xwoJBuq2Yxi9rFv6diWslnRzuTgDExUpsSQdlTUgk2NqRFbQpr0vlNsLwfmAKo2bjIzz6ju/6ss1AiE1NOiSjB9O0ZYXu6tfTLPrMInmvWcSq7RH1Pv1UdJ43kji5SHxHFzC1-o81pItk0ezwSqkAs8XQGNRcB1BSQC39yTTZmeZALpTsJ_Hc0taVpk56_85_OMLYSp2/fMmNI4Qc-BAG-DjyGXx606aS7_GtQj7ZBOCHj7ZY4Os=/samsung-flow-4-9-1704-0.appxbundle'
echo "${SHA256}" "${FILE_NAME}" | sha256sum --check
